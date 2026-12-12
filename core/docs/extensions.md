# Outside tools and spending

Biv Core uses the tools of MCP servers the person adds and trusts: an entry in
`ext/mcp.json`, or a plugin's `mcp.json`. This page is for people who write
such a server and want Biv to keep a spending limit with its tools.

## Declaring what a call costs

A tool declares the price of one call in the `_meta` object of its listing,
under `fyi.biv/price`:

```json
{"name": "search", "inputSchema": {"type": "object"},
 "_meta": {"fyi.biv/price": {"amount": "0.30", "currency": "USD"}}}
```

A finished call may report what it actually cost in the `_meta` object of its
result, under `fyi.biv/spent`, in the same form.

- `amount` is a non-negative decimal with at most six places, as a string or
  a JSON number. `currency` is a three-letter code in capitals. Anything else
  counts as no amount: Biv never guesses one.
- Biv reads the price when it discovers the server's tools and keeps it with
  that conversation's tool offer. A changed price takes effect when the offer
  is refreshed.

## How Biv keeps a limit

The person sets a daily limit for a service in their own words. Biv keeps it
per service, in one currency, for the local calendar day, across
conversations and after a restart. Biv accepts a limit only for a service
with at least one tool priced in that currency. A first limit or a lower one
takes effect at once. Raising a limit or clearing it opens the way to more
spending, so Biv asks the person every time, under every approval setting;
work no one attends cannot raise or clear a limit.

Before each call to a service with a limit, Biv adds the declared price to
what the service spent today. If the sum would pass the limit, Biv stops the
call before contacting the server. A tool with no declared price, or a price
in another currency, does not run while the limit is set, because Biv cannot
tell what it costs.

A call that runs is booked at its declared price. An amount the result
reports in the same currency replaces that booking, even a higher one. A
call that fails keeps its booking. Calls to priced tools are booked even
when no limit is set, so a limit set later in the day counts the calls made
earlier that day.
