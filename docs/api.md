# HTTP API

A read-only JSON API for members. Use it from the browser with your session,
or from your own tools with an API key. Errors are JSON with `status` and
`error`, and no response is cached.

## API keys

Create a key under **Account**, in **API keys**. Name it after the device or
app that uses it, and enter your current password, as two-factor changes ask.
After 20 wrong passwords in 15 minutes, creating keys pauses for that member.
The key is shown once; Folkweave keeps only a digest. Send it as:

```
Authorization: Bearer fwk_<12 characters>_<32 characters>
```

To connect Overlook, press **Connect** in Overlook instead. Folkweave shows
who is asking, asks for your password under the same limit, and gives Overlook
its own read-only key. See [connecting Overlook](suite.md#connecting-overlook).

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
| GET | `/api/v1/timeline` | A short summary of the 5 newest posts, for widgets |
| GET | `/api/v1/timeline?limit=N` | The same, for 1 to 20 posts |
| GET | `/api/v1/for-you` | Replies waiting for you, newest first |
| GET | `/api/v1/search?q=TEXT` | What matches in posts, replies and photo descriptions, newest first |
| GET | `/api/v1/shared?from=TIME&until=TIME` | What was posted between two times, newest first |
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

## Timeline summary

`GET /api/v1/timeline` is for dashboard widgets such as Overlook's. It holds
nothing that `/api/v1/posts` doesn't, in a smaller shape:

```json
{
  "group": {"title": "The Test Folks", "url": "https://people.example.org/"},
  "posts": [
    {
      "id": 42,
      "url": "https://people.example.org/posts/42",
      "kind": "post",
      "author": {"id": 3, "name": "Alice", "username": "alice"},
      "created_at": "2026-12-09T18:00:00Z",
      "edited": false,
      "text": "Summer at the lake https://photos.example.org/s/shr_...",
      "photos": 2, "clips": 0, "replies": 4, "poll": false,
      "event": {"title": "Picnic", "starts_at": "2026-12-12T12:00:00Z"},
      "photo": {"alt": "The jetty", "width": 1920, "height": 1280,
                "path": "/photos/ID", "thumbnail": "/photos/ID?width=320"}
    }
  ],
  "generated_at": "2026-12-09T18:05:00Z"
}
```

- `text` is one line of at most 280 characters, cut at a word where it can be,
  ending in an ellipsis when anything was left out. It is plain text: escape
  it before showing it in a page.
- `kind` is `post` or `repost`. A repost's `text`, counts and `photo` come
  from the original, and `repost_of` names its author. A removed original
  leaves an empty `text`.
- `event` and `photo` appear only when the post has them. `photo` is the first
  photo; fetch `path` or the 320-pixel `thumbnail` with the same key.
- `posts` is always an array, empty for a new group. `limit` must be a plain
  number from 1 to 20, given once; any other parameter answers 400.

## Replies waiting for you

`GET /api/v1/for-you` lists replies on your posts, and in discussions you
follow, that you have not dealt with. Overlook shows them on its Today page.

```json
{
  "items": [
    {"kind": "reply", "id": 31, "page_id": 42, "from": "Alice",
     "text": "Shall we take her on Sunday?", "about": "Gran is home from the hospital.",
     "at": "2026-12-28T10:15:00Z"}
  ],
  "more": false
}
```

- `kind` is `reply` on your own post, or `followed` in a discussion you follow.
  The reply is at `/posts/PAGE_ID#reply-ID`.
- `text` is at most 280 characters of the reply and `about` at most 120 of the
  post, each one line of plain text. Escape them before showing them in a page.
- A reply leaves the list when you mark Replies seen or answer after it in the
  same discussion. After 14 days it stays only on the Replies page. Reading
  this list marks nothing as seen.
- `limit` is a plain number from 1 to 20, given once; without it you get up to
  10. `more` says that others are waiting. Any other parameter answers 400.

## Search

`GET /api/v1/search?q=TEXT` finds what the Search page finds without its other
filters: posts, events, replies and photo descriptions, newest first. Overlook
uses it to search all your apps at once.

```json
{
  "items": [
    {"kind": "reply", "id": 31, "page_id": 42, "from": "Alice",
     "text": "The lake was freezing. I went in twice.", "at": "2026-08-02T10:15:00Z"},
    {"kind": "photo", "id": 40, "page_id": 40, "from": "Jules",
     "text": "The lake at sunset", "photo": "PHOTO_ID", "at": "2026-08-01T19:40:00Z"}
  ],
  "more": false
}
```

- `kind` is `post`, `reply` or `photo`. A post is at `/posts/PAGE_ID`, a reply
  at `/posts/PAGE_ID#reply-ID`, and a photo at `/posts/PAGE_ID/photos/PHOTO`.
- `text` is the passage that matched, one line of at most 280 characters.
- `q` is 1 to 120 characters, matched as written. `limit` works as above.
- Folkweave does not log or keep what you search for. A reverse proxy may write
  addresses, `q` included, to its access log; see that proxy's settings.

## Posts from a stretch of time

`GET /api/v1/shared` lists what was posted between two times, newest first.
Overlook's Sunday paper asks for one week. `from` and `until` are times with a UTC offset, such as
`2026-12-20T08:00:00Z`, at most 8 days apart; `until` itself is not included.
`limit` is 1 to 20, 20 without it. Anything else answers 400.

```json
{
  "items": [
    {"kind": "post", "id": 42, "page_id": 42, "from": "Alice",
     "text": "Gran is home from the hospital.",
     "photos": [{"id": "PHOTO_ID", "alt": "Gran on the porch", "width": 1920, "height": 1280}],
     "event": {"title": "Welcome home tea", "place": "Our place",
               "starts_at": "2026-12-30T15:00:00Z", "ends_at": "2026-12-30T17:00:00Z"},
     "at": "2026-12-23T10:15:00Z"}
  ],
  "more": false
}
```

- `text` is one line of at most 1,200 characters, or a poll's question when the
  post has no text. `photos` and `event` appear only when the post has them.
- Reposts are left out, and replies are not counted or listed.
- Reading the list marks nothing as seen.

`saved` shows only your own saved state. Responses never include password
hashes, session or invitation secrets, or photo bytes. An export holds only
your own posts, photos, and replies. A repost in an export includes the source
reference while the original remains available.

Writes go through the browser forms. A key can't make them.
