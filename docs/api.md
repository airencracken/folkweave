# HTTP API

A read-only JSON API for members. Use it from the browser with your session,
or from your own tools with an API key. Errors are JSON with `status` and
`error`, and no response is cached.

## API keys

Create a key under **Account**, in **API keys**. Name it after the device or
app that uses it. The key is shown once; Folkweave keeps only a digest. Send
it as:

```
Authorization: Bearer fwk_<12 characters>_<32 characters>
```

Folkweave's API only reads, so a key has one permission:

| Permission | Scope | Allows |
| --- | --- | --- |
| Read | `read` | Every route below, plus `/photos/ID`, `/clips/ID` and `/clips/ID/poster` |

Keys use the same scope rules as every Comfyware app (comfylib's
`apiscope`), so a permission added later is never granted to existing keys.
A key reads what its member can read and nothing else: it can't open web
pages, submit forms, post, reply, vote or export. A request that sends a key
is judged by the key alone, even if it also carries a session cookie.
`GET /api/v1/me` lists the caller's scopes in `scopes`, such as `["read"]`,
and says in `key` whether a key was used.

Each member can hold up to 10 keys. A key stops working at once when its
member revokes it, when an owner suspends the member or resets their password
(both revoke every key, in the same step that ends their sessions), and while
the member is suspended. Folkweave has no self-service password change or
email reset; `set-password` is the only way a password changes.

Refusals follow RFC 6750:

| Situation | Status | `WWW-Authenticate` |
| --- | --- | --- |
| No key or session | 401 | `Bearer realm="folkweave"` |
| A key that is unknown, revoked, malformed, or sent twice | 401 | `Bearer realm="folkweave", error="invalid_token"` |
| A key without the route's permission | 403 | `Bearer realm="folkweave", error="insufficient_scope", scope="read"` |

A refusal never repeats the key. A photo or clip asked for with a bad key
answers 404, as it does when signed out.

## Routes

| Method | Route | Result |
| --- | --- | --- |
| GET | `/api/v1/me` | Your member profile, with `scopes` and `key` |
| GET | `/api/v1/posts` | Up to 20 newest posts |
| GET | `/api/v1/posts?before=CURSOR` | The next page |
| GET | `/api/v1/posts/ID` | A post and up to 500 replies, oldest first |
| GET | `/photos/ID` | A photo as JPEG |
| GET | `/account/export` | Your ZIP archive |

A list response has `posts` (array), `next` (cursor string, empty on the last
page), and `anchor` (integer). Use `next` as given; do not build cursors.

A post has `id`, `author`, `body`, `created_at`, `edited`, `revision`,
`photos`, `reply_count`, and `saved`. The single-post response adds `replies`.
Timestamps are RFC 3339 in UTC. A photo has `id`, `alt`, `width`, and `height`;
fetch its bytes from `/photos/ID`. An author has `id`, `username`, `name`,
`bio`, and `role`. A reply has `id`, `author`, `body`, and `created_at`.

A repost includes a `repost` object with `kind` (`post` or `reply`), the original
`post_id`, and a `reply_id` for replies. Its `original` preview contains
`author_id`, `author_name`, text in `body`, and photo metadata when present.
When the original is removed, the repost has only `kind`.

Every post has a `clips` array, empty when it has none. Each clip has `id`,
`alt`, `kind` (`webm` or `mp4`), `size` in bytes, `width` and `height` when
the file states them, and `poster` (whether `/clips/{id}/poster` exists). The
clip itself is at `/clips/{id}` and supports range requests.

A post with a poll has a `poll` object with `question`, `multiple`, `closed`,
`voters` (how many people voted), an optional `closes_at`, and `choices`. Each
choice has `position`, `label`, `votes`, `percent`, `selected` (your own vote),
and `voters`, the names of the members who chose it. Votes are not anonymous.

`saved` shows only your own saved state. Responses never include password
hashes, session or invitation secrets, or photo bytes. An export holds only
your own posts, photos, and replies. A repost in an export includes the source
reference while the original remains available.

Writes go through the browser forms. A key can't make them.
