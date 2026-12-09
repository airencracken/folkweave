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
