# The in-product assistant, and where the free ceiling is

## The honest shape

Two different things get called "an AI assistant", and only one of them can be free
forever:

**1. An assistant that answers from the platform's own data (free, no limits, cannot
invent).** It answers questions by running queries we already have: "which vehicles
were late today", "where was 4821 yesterday at 4", "how much fuel did the Riyadh trucks
burn this week", "who entered the warehouse fence after midnight". Every answer is a
query plus a template, and every answer can show the rows it came from. It costs
nothing per question, it works offline, and it cannot hallucinate because it never
generates facts - it selects and formats them. This is the assistant that ships with
the product.

**2. A general language model (free tier has hard limits).** A free hosted LLM tier
gives a small number of requests per minute and per day, with no uptime promise, and it
can produce a confident wrong sentence. It is fine for polishing a sentence a human
wrote; it is not something to put in front of a paying customer as the product's brain,
and it is not something the business can depend on at zero cost.

## What ships, phase by phase

- **Phase 5**: the query assistant. A fixed catalogue of intents (where, who, how far,
  how long, how much, when, exceptions), each with a typed query, a permission check
  against the caller's tenant and role, and an answer template in Arabic. Tests assert
  that every intent returns rows consistent with the raw query, and that a viewer role
  cannot ask about another tenant.
- **Phase 6**: the assistant explains exceptions ("three vehicles idled more than 20
  minutes at the same warehouse") and drafts a message the manager can send. Still
  queries and templates, still free.
- **Later, optional**: if a customer pays for it, a language model can rewrite the
  assistant's answers in a nicer voice. It never becomes the source of a fact, and the
  product keeps working with the model switched off.

## The ceiling, stated plainly

- Free query assistant: no per-question cost, no vendor, no data leaving the server.
- Free LLM tier: roughly tens of requests per minute at best, no SLA, quality drift,
  and a data-protection question the moment a customer's location history is pasted
  into someone else's API. That is why it is not the product's brain.
