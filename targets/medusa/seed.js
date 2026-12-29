// Run with `medusa exec`: an admin user and two orders, each with a payment
// authorized by the system provider. Writes their ids and an admin token to
// the file named by SEED_OUT.
const fs = require("fs")
const {
  createRegionsWorkflow,
  createOrderWorkflow,
  createOrderPaymentCollectionWorkflow,
  createPaymentSessionsWorkflow,
} = require("@medusajs/medusa/core-flows")
const { Modules, generateJwtToken } = require("@medusajs/framework/utils")

exports.default = async ({ container }) => {
  const users = container.resolve(Modules.USER)
  const auth = container.resolve(Modules.AUTH)
  const payments = container.resolve(Modules.PAYMENT)

  const email = "admin@example.test"
  const user = await users.createUsers({ email })
  const identity = await auth.createAuthIdentities({
    provider_identities: [{ provider: "emailpass", entity_id: email }],
    app_metadata: { user_id: user.id },
  })
  const token = generateJwtToken(
    {
      actor_id: user.id,
      actor_type: "user",
      auth_identity_id: identity.id,
      auth_provider: "emailpass",
      app_metadata: { user_id: user.id },
    },
    { secret: process.env.JWT_SECRET, expiresIn: "30d" }
  )

  const {
    result: [region],
  } = await createRegionsWorkflow(container).run({
    input: {
      regions: [
        { name: "test", currency_code: "usd", payment_providers: ["pp_system_default"] },
      ],
    },
  })

  const out = { token, payments: {} }
  for (const [name, amount] of [["a", 100], ["b", 200]]) {
    const { result: order } = await createOrderWorkflow(container).run({
      input: {
        email: `${name}@example.test`,
        currency_code: "usd",
        region_id: region.id,
        items: [{ title: "item", quantity: 1, unit_price: amount }],
      },
    })
    const {
      result: [collection],
    } = await createOrderPaymentCollectionWorkflow(container).run({
      input: { order_id: order.id, amount },
    })
    const { result: session } = await createPaymentSessionsWorkflow(container).run({
      input: { payment_collection_id: collection.id, provider_id: "pp_system_default" },
    })
    const payment = await payments.authorizePaymentSession(session.id, {})
    out.payments[name] = payment.id
  }
  fs.writeFileSync(process.env.SEED_OUT, JSON.stringify(out))
}
