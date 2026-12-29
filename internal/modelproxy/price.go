package modelproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Money is kept in billionths of a dollar. A price in dollars per million
// tokens is that many thousands of them per token.
type nanoUSD int64

const usd nanoUSD = 1e9

func (n nanoUSD) dollars() float64 { return float64(n) / float64(usd) }

func (n nanoUSD) String() string { return fmt.Sprintf("$%.4f", n.dollars()) }

func fromDollars(d float64) nanoUSD { return nanoUSD(d * float64(usd)) }

// rate is a price per token.
type rate struct{ in, out, write5m, write1h, read nanoUSD }

type price struct {
	base rate
	// long applies to the whole request when its prompt is over longOver
	// tokens (0: no long-context price).
	long     rate
	longOver int
}

// Prices per token in billionths of a dollar, i.e. thousandths of the list
// price per million tokens. A model that is not listed is refused.
var prices = map[string]price{
	"claude-sonnet-5-6": {base: rate{in: 2000, out: 10000, write5m: 2500, write1h: 4000, read: 100}},
	"claude-haiku-5-5": {
		base:     rate{in: 100, out: 500, write5m: 125, write1h: 200, read: 10},
		long:     rate{in: 500, out: 2500, write5m: 625, write1h: 1000, read: 50},
		longOver: 100_000,
	},
}

func (p price) at(promptTokens int) rate {
	if p.longOver > 0 && promptTokens > p.longOver {
		return p.long
	}
	return p.base
}

// Request fields whose effect on the bill is known. Anything else (fallbacks
// to another model, fast mode, data residency, server containers) is refused.
var priceable = []string{
	"model", "messages", "system", "max_tokens", "metadata", "stop_sequences", "stream",
	"temperature", "top_k", "top_p", "tools", "tool_choice", "thinking", "output_config",
	"cache_control", "service_tier",
}

const (
	// overhead covers what the API adds to a prompt (the tool-use system
	// prompt, message framing).
	overhead = 2000
	// imageTokens is charged per inline image, whose size in tokens depends
	// on its pixels, not its bytes.
	imageTokens = 10_000
)

// estimate is the most a request can cost.
type estimate struct {
	price price
	cost  nanoUSD
	ttl1h bool
}

// worstCase prices a request before it is sent: every byte of the body as one
// input token (a token is at least a byte of text), written to the cache at
// the highest rate the request asks for, plus max_tokens of output.
func worstCase(body []byte, req map[string]any) (estimate, error) {
	for k := range req {
		if !slices.Contains(priceable, k) {
			return estimate{}, fmt.Errorf("request field %q has no known price", k)
		}
	}
	model, _ := req["model"].(string)
	p, ok := prices[model]
	if !ok {
		return estimate{}, fmt.Errorf("unknown model %q: it has no price", model)
	}
	n, _ := req["max_tokens"].(json.Number)
	max, err := n.Int64()
	if err != nil || max <= 0 || max > 1_000_000 {
		return estimate{}, errors.New("max_tokens must be between 1 and 1000000")
	}
	tools, _ := req["tools"].([]any)
	for _, t := range tools {
		m, _ := t.(map[string]any)
		if typ, _ := m["type"].(string); typ != "" && typ != "custom" {
			return estimate{}, fmt.Errorf("server tool %q has charges stutter cannot bound", typ)
		}
	}
	e := estimate{price: p, ttl1h: strings.Contains(string(body), `"1h"`)}
	images := 0
	if err := checkBlocks([]any{req["system"], req["messages"]}, &images); err != nil {
		return estimate{}, err
	}
	tokens := len(body) + overhead + images*imageTokens
	r := p.at(tokens)
	in := r.write5m
	if e.ttl1h {
		in = r.write1h
	}
	// A workspace can default to US-only inference, at 1.1 times the price.
	e.cost = (nanoUSD(tokens)*in + nanoUSD(max)*r.out) * 11 / 10
	return e, nil
}

// checkBlocks refuses content whose token count the body does not bound:
// files and URLs the API fetches, binary documents, and references that the API
// expands to a whole tool definition each time they appear.
func checkBlocks(v any, images *int) error {
	switch x := v.(type) {
	case []any:
		for _, y := range x {
			if err := checkBlocks(y, images); err != nil {
				return err
			}
		}
	case map[string]any:
		typ, _ := x["type"].(string)
		switch typ {
		case "tool_use": // its input is the tool's own data, not content blocks
			return nil
		case "tool_reference", "container_upload":
			return fmt.Errorf("a %s block cannot be priced in advance", typ)
		case "image", "document":
			src, _ := x["source"].(map[string]any)
			kind, _ := src["type"].(string)
			switch {
			case typ == "image" && kind == "base64":
				*images++
			case typ == "document" && (kind == "text" || kind == "content"):
			default:
				return fmt.Errorf("a %s from a %q source cannot be priced in advance", typ, kind)
			}
		}
		for _, y := range x {
			if err := checkBlocks(y, images); err != nil {
				return err
			}
		}
	}
	return nil
}

// Usage is the token count of one reply.
type Usage struct {
	Input         int `json:"input_tokens"`
	Output        int `json:"output_tokens"`
	CacheWrite    int `json:"cache_creation_input_tokens"`
	CacheRead     int `json:"cache_read_input_tokens"`
	CacheCreation *struct {
		W5m int `json:"ephemeral_5m_input_tokens"`
		W1h int `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation,omitempty"`
	InferenceGeo string `json:"inference_geo,omitempty"`
}

func (e estimate) actual(u Usage) nanoUSD {
	r := e.price.at(u.Input + u.CacheWrite + u.CacheRead)
	w5, w1 := u.CacheWrite, 0
	if e.ttl1h {
		w5, w1 = 0, u.CacheWrite
	}
	if c := u.CacheCreation; c != nil && c.W5m+c.W1h == u.CacheWrite {
		w5, w1 = c.W5m, c.W1h
	}
	cost := nanoUSD(u.Input)*r.in + nanoUSD(u.Output)*r.out + nanoUSD(w5)*r.write5m +
		nanoUSD(w1)*r.write1h + nanoUSD(u.CacheRead)*r.read
	if u.InferenceGeo == "us" {
		cost = cost * 11 / 10
	}
	return cost
}
