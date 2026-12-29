package modelproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
)

// A message is kept as raw JSON values, so a tool's input keeps the bytes and
// key order the model produced.
type object = map[string]json.RawMessage

func str(raw json.RawMessage) string {
	var s string
	json.Unmarshal(raw, &s)
	return s
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// assemble builds the final message from a complete event stream. A stream
// that ended early, carried an error or used an event this cannot rebuild is
// an error: it must not be replayed as if it were the whole reply.
func assemble(stream []byte) ([]byte, error) {
	var msg, usage object
	var blocks []object
	partial := map[int]*bytes.Buffer{}
	grow := func(i int, key, add string) {
		blocks[i][key] = raw(str(blocks[i][key]) + add)
	}
	done, gotDelta := false, false
	for _, line := range bytes.Split(stream, []byte("\n")) {
		data, ok := bytes.CutPrefix(bytes.TrimRight(line, "\r"), []byte("data:"))
		if !ok {
			continue
		}
		var ev struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message object `json:"message"`
			Block   object `json:"content_block"`
			Delta   object `json:"delta"`
			Usage   object `json:"usage"`
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return nil, fmt.Errorf("unreadable event: %w", err)
		}
		switch ev.Type {
		case "message_start":
			msg = ev.Message
			if json.Unmarshal(msg["usage"], &usage) != nil || usage == nil {
				return nil, errors.New("message_start has no usage")
			}
		case "content_block_start":
			if msg == nil || ev.Block == nil || ev.Index != len(blocks) {
				return nil, errors.New("content blocks missing or out of order")
			}
			blocks = append(blocks, ev.Block)
		case "content_block_delta":
			i := ev.Index
			if i < 0 || i >= len(blocks) {
				return nil, errors.New("delta for an unknown block")
			}
			switch t := str(ev.Delta["type"]); t {
			case "text_delta":
				grow(i, "text", str(ev.Delta["text"]))
			case "thinking_delta":
				grow(i, "thinking", str(ev.Delta["thinking"]))
			case "signature_delta":
				grow(i, "signature", str(ev.Delta["signature"]))
			case "input_json_delta":
				if partial[i] == nil {
					partial[i] = &bytes.Buffer{}
				}
				partial[i].WriteString(str(ev.Delta["partial_json"]))
			case "citations_delta":
				var c []json.RawMessage
				json.Unmarshal(blocks[i]["citations"], &c)
				blocks[i]["citations"] = raw(append(c, ev.Delta["citation"]))
			default:
				return nil, fmt.Errorf("unknown delta type %q", t)
			}
		case "content_block_stop":
			if p := partial[ev.Index]; p != nil && p.Len() > 0 {
				if !json.Valid(p.Bytes()) {
					return nil, errors.New("tool input was cut off")
				}
				blocks[ev.Index]["input"] = p.Bytes()
			}
		case "message_delta":
			if msg == nil {
				return nil, errors.New("message_delta before message_start")
			}
			maps.Copy(msg, ev.Delta)
			for k, v := range ev.Usage { // cumulative
				if string(v) != "null" {
					usage[k] = v
					gotDelta = gotDelta || k == "output_tokens"
				}
			}
		case "message_stop":
			done = true
		case "error":
			return nil, fmt.Errorf("error event: %s", data)
		}
	}
	if !done || !gotDelta || msg == nil {
		return nil, errors.New("the stream ended before the reply did")
	}
	if blocks == nil {
		blocks = []object{}
	}
	msg["content"] = raw(blocks)
	msg["usage"] = raw(usage)
	return json.Marshal(msg)
}

// events turns a whole message back into the event stream the client asked for.
func events(message []byte) ([]byte, error) {
	var msg, usage object
	var blocks []object
	if err := json.Unmarshal(message, &msg); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(msg["content"], &blocks); err != nil {
		return nil, err
	}
	json.Unmarshal(msg["usage"], &usage)
	var out bytes.Buffer
	emit := func(typ string, fields map[string]any) {
		fields["type"] = typ
		fmt.Fprintf(&out, "event: %s\ndata: %s\n\n", typ, raw(fields))
	}
	start := maps.Clone(msg)
	start["content"] = raw([]any{})
	start["stop_reason"] = raw(nil)
	start["stop_sequence"] = raw(nil)
	stop := map[string]any{"stop_reason": msg["stop_reason"], "stop_sequence": msg["stop_sequence"]}
	if d, ok := msg["stop_details"]; ok { // why Claude refused
		start["stop_details"], stop["stop_details"] = raw(nil), d
	}
	first := maps.Clone(usage)
	if first == nil {
		first = object{}
	}
	first["output_tokens"] = raw(1)
	start["usage"] = raw(first)
	emit("message_start", map[string]any{"message": start})
	for i, b := range blocks {
		delta := func(d map[string]any) { emit("content_block_delta", map[string]any{"index": i, "delta": d}) }
		open := maps.Clone(b)
		var deltas []map[string]any
		add := func(kind, field string, value any) {
			deltas = append(deltas, map[string]any{"type": kind, field: value})
		}
		switch str(b["type"]) {
		case "text":
			open["text"] = raw("")
			delete(open, "citations")
			add("text_delta", "text", str(b["text"]))
			var cites []json.RawMessage
			json.Unmarshal(b["citations"], &cites)
			for _, c := range cites {
				add("citations_delta", "citation", c)
			}
		case "tool_use":
			open["input"] = raw(map[string]any{})
			add("input_json_delta", "partial_json", string(b["input"]))
		case "thinking":
			open["thinking"], open["signature"] = raw(""), raw("")
			add("thinking_delta", "thinking", str(b["thinking"]))
			add("signature_delta", "signature", str(b["signature"]))
		}
		emit("content_block_start", map[string]any{"index": i, "content_block": open})
		for _, d := range deltas {
			delta(d)
		}
		emit("content_block_stop", map[string]any{"index": i})
	}
	emit("message_delta", map[string]any{
		"delta": stop,
		"usage": map[string]any{"output_tokens": usage["output_tokens"]},
	})
	emit("message_stop", map[string]any{})
	return out.Bytes(), nil
}
