# Comfyware connections

Each Comfyware app keeps its own accounts, sessions, and data. These
connections are optional and off by default. Set them in your service
configuration or the Compose `.env` file, then restart.

## Apps menu

Set `FOLKWEAVE_APPS` to a JSON list of app IDs and their public addresses. The
menu leaves out the current app. For example:

```sh
FOLKWEAVE_APPS='[{"id":"imvault","url":"https://photos.example.org"},{"id":"songstead","url":"https://music.example.org"},{"id":"witmoot","url":"https://discuss.example.org"},{"id":"folkweave","url":"https://people.example.org"},{"id":"tidings","url":"https://read.example.org"}]'
```

Folkweave refuses to start with unknown or repeated IDs, or addresses with
credentials, queries, or fragments. The menu gives no access to the other apps,
and Folkweave contacts none of these addresses except Imvault's, for album
cards.

## Imvault album cards

When `FOLKWEAVE_APPS` includes Imvault, a post containing one of its album
share links (`https://photos.example.org/s/shr_...`) gets a card: the album's
cover collage, title, number of photos and clips, and when the link stops
working. A link to any other address stays a plain link.

- When the post is published or edited, Folkweave asks the configured Imvault
  address for the link's summary and up to four cover thumbnails. It sends no
  cookies or account details, follows no redirects, and gives up after five
  seconds. It takes only the path from the thumbnail addresses in Imvault's
  reply, so it never contacts any other host.
- This happens in the background, so sharing never waits for Imvault. The card
  appears when Imvault has answered, usually within a second; reload the page
  to see it. Folkweave asks about at most two links at once and keeps up to 32
  waiting; past that, a link stays plain until the post is edited. If the post
  is edited while Imvault is answering, the answer is thrown away and the
  edited text decides the card. On shutdown, Folkweave lets fetches already
  under way finish while the server stops, then cancels the rest.
- The thumbnails are decoded and saved again as small JPEGs, so only pixels are
  kept. Members load them from Folkweave, never from Imvault, and only while
  signed in.
- The card lasts as long as the link. Once the link expires, the post shows the
  plain link at once, and the copy is deleted within ten minutes. Folkweave asks
  Imvault again about each card every hour, and removes the card as soon as
  Imvault says the link no longer works, for example because its owner revoked
  it. If Imvault cannot be reached, the card stays until it expires.
- Removing Imvault from `FOLKWEAVE_APPS` deletes every card at the next check.
- The link is a key to the album, so Folkweave never writes it to the log.
  Anyone who can read the post can open the album, as with any pasted link.

Cards are part of the database, so backups include them until they expire.
Exports keep the link, title, size, and deadline, but not the thumbnails.

## Share to Folkweave

Other apps can start a Folkweave post for someone. Imvault's **Share to
Folkweave** uses this. The contract:

```
GET <FOLKWEAVE_BASE_URL>/share?text=<words>&url=<link>
```

- Folkweave is always served at the root of its origin (`FOLKWEAVE_BASE_URL`
  can't have a path), so the address is the configured origin followed by
  `/share`. If a proxy publishes Folkweave under a path prefix, it must strip
  that prefix before passing requests on, and the sending app should link to
  the prefixed address.
- Both parameters are optional, but at least one is needed. They can come in
  either order, encoded as an ordinary query string (for example Go's
  `url.Values.Encode`). Each may appear once; other parameters are ignored.
- `text` is up to 500 characters (and 1,000 bytes). Line breaks and runs of
  spaces become single spaces; control characters are refused.
- `url` is an absolute `http` or `https` address of up to 1,500 bytes, without
  a username or password, spaces, quotes or angle brackets.
- Folkweave fills in the composer with the text, a blank line and the link,
  and says that nothing is posted until the member presses **Share**. It never
  posts by itself. The member can edit the draft, add photos, clips, an event
  or a poll, or leave. An Imvault album share link becomes an album card once
  the post is shared, as above.
- A request that breaks these rules answers 400 with the timeline, an empty
  composer and a short explanation. Shorten the text before sending rather
  than relying on Folkweave to cut it.
- Signed-out visitors are sent to sign in. A checked draft waits in a
  15-minute, HTTP-only, same-site cookie and opens again once, right after
  signing in with a password, two-factor code or community account. Nothing
  from the request is logged.
- The read-only demo has no `/share` page.

## Connecting Overlook

A member connects Overlook by pressing **Connect** there. The browser opens
`/connect` on Folkweave, where the member checks who is asking and enters
their password. Overlook's server then gets a read-only key, which never
reaches the browser.

- Overlook must reach Folkweave at `FOLKWEAVE_BASE_URL`. Requests for any
  other host are refused, as everywhere in Folkweave. The address must use
  HTTPS, or HTTP on the same machine, unless you allow
  [plain HTTP on a home network](#plain-http-on-a-home-network).
- `/connect/about`, `/connect/token` and `/connect/end` are called by
  Overlook's server, with no session. A proxy that asks for its own sign-in
  must let them through.
- The key is listed under **Account**, in **API keys**, as
  `Overlook (home.example.org)`. It counts toward the member's 10 keys and
  stops working when revoked there, when the member is suspended, or when an
  owner resets their password. Suspension and a reset also end an
  approval that Overlook has not finished using.
- Someone signed out signs in first, then returns to the same page. A waiting
  share draft opens before it.
- The read-only demo has no `/connect` page.

## Plain HTTP on a home network

If you only use Folkweave at home and have no HTTPS, `FOLKWEAVE_HOME_HTTP=true` lets it
connect to Overlook over plain HTTP at a private IP address, such as
`http://192.168.1.20:8084`. Set `OVERLOOK_HOME_HTTP=true` on Overlook too.

Nothing sent this way is encrypted: other devices on your network could read
passwords and keys. Leave it off if you don't trust every device on the
network, or if Folkweave can be reached from the internet.

To use a name, or an address outside the private ranges, list it instead of
`true`: `FOLKWEAVE_HOME_HTTP="nas.local,100.64.0.0/10"`. Private addresses still
work. A name keeps working when your router gives the machine another number.

## Community sign-in

Register Folkweave with an OpenID Connect provider, using the callback
`https://your-folkweave.example.org/auth/shared/callback` (your
`FOLKWEAVE_BASE_URL` followed by `/auth/shared/callback`). Then set:

```sh
FOLKWEAVE_SHARED_ISSUER="https://identity.example.org"
FOLKWEAVE_SHARED_CLIENT_ID="folkweave"
FOLKWEAVE_SHARED_CLIENT_SECRET="keep-this-in-your-protected-service-configuration"
```

The issuer must use HTTPS, except a loopback address for testing. Give each app
its own client registration, and protect the secret.

To link your identity, sign in with your password, open the **Account** menu,
and choose **Community sign-in**. After that, the sign-in page offers it.
Folkweave never creates an account from an identity or links one by email.
Invitations and suspensions still apply. Unlinking leaves your password
working, and signing out of Folkweave does not sign you out elsewhere. Keep a
working owner password for when the provider is down.

Linked identities are stored in the database and included in backups. A
sign-in in progress expires after five minutes or when the server restarts.
