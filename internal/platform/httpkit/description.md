Double-entry ledger: ledgers, assets, accounts, transactions, holds, reversals,
balances and statements.

## Surfaces
Every operation belongs to a CQRS surface, marked in `x-kumi-surface`: every `GET` is
`query` and every other method is `write`. `write` operations answer from the source of
truth. `query` operations answer from a projection that is eventually consistent,
usually within a second.

## Reading after a write
A write returns the resource it created or changed, with its `version`. Use that body
when you need the result right away. A `GET` sent right after it may not see the change
yet: without `min_version` it answers what the projection has, which can be the previous
version or `404` for a resource just created. To read your own write, send the `version`
the write returned as `min_version`. If the projection has not reached it, the response
is `409` `KURA-0026` with `Retry-After`; retry after that many seconds.

## Tenant
The tenant comes only from the `tid` claim of the access token. It never appears in a
path, body or header.

## Scopes
The access token is a JWT signed with `ES256`, the only algorithm accepted, and validated against the
issuer's JWKS; `iss`, `aud` and `exp` are required. A token that fails validation is
`401` `KUMI-0002`. Each operation needs one scope in the space-separated `scope` claim;
without it the response is `403` `KUMI-0004`. A write scope does not grant reads.

The scope of each operation is in its `security` requirement (`bearerAuth`). The
`x-kumi-scopes` block at the root of this document declares every scope with its
description, the console page it serves, who may call it (`callers`: a person or an app, on
the tenant of the token) and its marks: `money` (DPoP-bound token and,
for a person, multi-factor authentication) and `step_up` (a token issued to a person must
prove multi-factor authentication, unless the tenant made it optional; an app's token
passes). A person's token without the proof is answered `401` `KUMI-0002` with an
`insufficient_user_authentication` challenge (RFC 9470). Reversing a transaction needs
`kura:transactions:reverse`, apart from posting it.

`kura:transactions:write`, `kura:transactions:reverse` and `kura:holds:write` move money:
they take only a DPoP-bound
token (`Authorization: DPoP <token>` with a `DPoP` proof, RFC 9449), and a token issued
to a person must prove multi-factor authentication. Otherwise the answer is `401`
`KUMI-0002` with a `WWW-Authenticate: DPoP` challenge.
`GET /kura/v1/holders/{holder_id}/accounts` lists accounts, so it needs `kura:accounts:read`.

## Holders
A holder is the person (`individual`, with a CPF) or company (`company`, with a CNPJ) an
account belongs to. `document` is sent with or without punctuation and stored with digits
only (a CNPJ may also have letters, uppercased); its check digits are validated. A document
is unique per tenant and cannot be changed. Documents are personal data: they never appear
in error responses.

## Money
`amount` is a string holding an integer in the asset's minor unit (`"150075"` of `BRL`
is R$ 1500.75). The scale comes from the asset catalog. Values fit in a signed 64-bit integer.

## Legs
A transaction is a list of legs, each with a `direction` and an `amount` greater than
zero. For each asset, the sum of debits must equal the sum of credits. A fee is an extra
leg of the same transaction.

## Fees
A route may have one fee package (`/kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees`).
Every posting by that route, and every hold committed by it, gets the package's fee legs
(`kind: fee`) in the same transaction, after the route legs: the payment and its fee
succeed or fail together. `POST .../fees/simulation` runs the same calculation without
posting. The rules are on putFeePackage.

Every account has a `normal_side`. A leg whose `direction` equals it increases the
balance; the opposite direction decreases it. Balances are expressed on the normal side,
so a positive value is the expected one.

## Balance keys
An account holds one balance per asset and `balance_key`. When `balance_key` is omitted,
it is `default`. A balance is created on first use.

## Idempotency
Operations that move money require `Idempotency-Key`; without it the answer is `400`
`KUMI-0007`. Every other operation that changes something takes the header as optional,
with the same rules. Without it, repeating a creation is refused by what is unique in the
resource (`409` `KURA-0025`), and repeating an update applies it again. Send a key on
every write, and repeat a request that got no answer with the same key and the same body.

A replay returns the original status and body with `Idempotent-Replayed: true`, a refusal
(`4xx`) included; only `createHolder` and `updateHolder` answer the holder as it is now. The
same key with a different body is `422` `KUMI-0008`; a key still being processed is `409`
`KUMI-0009`. `KUMI-0006`, `KUMI-0009` and `5xx` answers are not kept, so the same key can be
sent again. A key belongs to one operation of the tenant and is kept for 7 days.

## Query parameters
A query parameter is either absent or has a value. A parameter sent with an empty or
blank value (`?holder_id=`) never means "no filter": it answers `400` `KUMI-0001` with
`errors[]` `{field: query.<parameter>, code: KUMI-0010}`. This holds for filters (`holder_id`,
`ledger_id`, `alias`, `asset`, `balance_key`, `status` and the like) and for `limit`,
`cursor`, `min_version`, `at`, `from` and `to`, on both surfaces.

## Errors
All errors are `application/problem+json` (RFC 9457). Decide by `code`, never by
`title` or `detail`. Codes are listed in the Kumi error catalog, and each operation lists the
codes it can return in `x-kumi-error-codes`. A field error names where the field is:
`body.legs[0].amount`, `query.limit`, `path.account_id`, `header.Idempotency-Key`.

Each `409` that is not about the state of the resource has its own code:

| Code | Meaning | Retry |
|---|---|---|
| `KUMI-0006` | The write lost to concurrent ones. Nothing was written | Yes: the same request, after a short random wait |
| `KUMI-0009` | A request with the same `Idempotency-Key` is still running | Yes: the same request, after a short wait |
| `KURA-0025` | A value that must be unique is already used: a ledger's name, an asset or route code, an account's alias, a holder's document or an `external_id` | No: use another value, or the resource that already has it |
| `KURA-0026` | The read has not reached `min_version` | Yes: the same read, after the seconds in `Retry-After` |

`429` `KUMI-0012`, `500` `KUMI-0014` and `503` `KUMI-0015` can also be retried. Any other
`4xx` answers the same until the request or the resource changes.

## Tracing
Send `traceparent` (W3C) to propagate a trace. Errors echo the `trace_id`.

