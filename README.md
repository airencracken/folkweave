# Folkweave

<img src="internal/folkweave/static/loom.webp" alt="Folkweave’s little wooden loom" width="144" height="144" align="right">

A private timeline for your people. A thought, a photograph, a bit of your day.

Folkweave is a small, self-hosted Comfyware app for friends, family, or any
group who choose each other. Each installation has its own accounts and
invite-only membership; owners can also let people ask to join. Members can see
everything the group has posted.

Current release: **[0.22.0](https://github.com/airencracken/folkweave/releases/tag/v0.22.0)**. [What's new](docs/release-notes.md)

<br clear="right">

[Comfyware](https://comfyware.org/) · [Project page](https://comfyware.org/folkweave/) · [Help and bugs](https://github.com/airencracken/folkweave/issues)

## Try it

Build with Go 1.26.12 or later (or 1.27.5 or later on the 1.27 series), then
start the demo:

```sh
make build
./dist/folkweave demo
```

Open <http://127.0.0.1:8084> and sign in as `demo` with the password
`folkweave-demo-only`. The demo has fictional people and photos. It listens
only on loopback and deletes its data when it stops.

Run `./dist/folkweave demo --read-only` to browse the same sample without
signing in. To share the sample with others, see the
[hosting instructions](docs/deployment.md#host-the-read-only-demo).

## Install

Install a [Linux archive or Debian package](docs/releases.md), run it with
[Docker Compose](docs/containers.md), or use the
[Comfyware Gentoo overlay](https://github.com/airencracken/comfyware#add-the-overlay).

Create the first owner in the browser with `folkweave setup`, or in the terminal:

```sh
./dist/folkweave create-owner --data-dir ./data --username owner --name "Your name" --title "Our people"
./dist/folkweave serve --data-dir ./data
```

`create-owner` asks for the password twice without echoing it. Run it again to
add another owner; it leaves the group's settings alone. [Setup](docs/setup.md)
covers both paths, and [Comfyware connections](docs/suite.md) covers the
optional Apps menu and community sign-in.

Behind an HTTPS reverse proxy, give the public origin and the proxy's address:

```sh
./dist/folkweave serve --data-dir ./data --listen 127.0.0.1:8084 \
  --base-url https://folkweave.example.org --trusted-proxies 127.0.0.1/32,::1/128
```

Read [hosting](docs/deployment.md) and [backups](docs/automatic-backups.md)
before you invite anyone.

## What members can do

- Join with an invitation link and see the group's earlier posts, or, when an
  owner allows it, ask to join and wait for an owner to approve the request.
- Post short or long text, links, and up to ten photos with descriptions.
- Paste an Imvault album share link to show the album as a card for as long as
  the link works.
- Expand **Add an event** in the composer to share a date, time, and place. Members can RSVP and download a calendar file. Event times use your account time zone. Edit the original post to update the plan.
- Add up to three WebM or MP4 video clips to a post, shared without
  converting them. See [video clips](docs/clips.md).
- Expand **Add a poll** to ask a question with two to ten answers, single or
  multiple choice, with an optional closing time. Votes are not anonymous. See
  [polls](docs/polls.md).
- Open a photo and browse the rest of that post's photos in order.
- Search posts, replies, and photo descriptions by keyword, author, date
  range, or kind. Date filters include both endpoints and use UTC.
- Reply, save posts for later, and edit or remove their own words.
- See important posts at the top of the timeline when an owner pins them.
- Open **Catch up** to read from a private bookmark, oldest first. Use
  **Mark caught up** to move the bookmark.
- From Catch up, open **On this day** to revisit original posts and photos
  from the same date in earlier years, in your chosen timezone.
- Open **Replies** for responses to their posts and new replies in
  conversations they follow. **New replies** shows only replies they have yet
  to mark seen. **Mark replies seen** clears the new labels.
- Use **Search saved posts** on your Saved page to find a post, reply or photo
  description in a discussion you saved. The search uses your own saved list.
- Repost another member’s post or reply to the timeline, with credit and a link
  to the original.
- Pick a display timezone under **Account**, in **Times and dates**.
- Choose System, Light, or Dark, and a color palette, from the **Account** menu.
- Download their own posts, photos, clips, and replies from **Account**.
- Create read-only API keys for their own tools, such as a dashboard widget,
  under **Account**, in **API keys**, by entering their current password. See
  the [API](docs/api.md).
- Connect Overlook by pressing **Connect** there, without copying a key.

The timeline is newest first and has an end. Posting, replying, and every
other form work without JavaScript.

Folkweave resizes shared photos to at most 1920 pixels, converts them to JPEG,
and strips their metadata. Each upload can be up to 5 MiB and 20 megapixels.
**Folkweave does not keep your originals**, so keep them somewhere else, such
as Imvault.

Everyone in an installation sees the same timeline. Parent-managed accounts
and reviewed feeds are not built. [Product notes](docs/product.md) describe
the scope.

## Running the group

Owners see **Admin** in the main navigation. It holds three pages:

- **Settings**: the group's name, description, site colors, requests to join,
  and backup status.
- **Invitations**: create links that admit 1 to 50 people. Choose an expiry in
  days, with seven days as the default. Leave it blank or enter zero for no
  expiry. Each link is shown once.
  Use **Show open invitations** to find links that still have uses left.
  **Older invitations** continues through the list in groups of 100.
- **Metrics**: health totals for the installation.

Suspend or restore a member under **People**. Suspending ends their sessions,
revokes their API keys, and keeps their posts.

### Who can join

Folkweave is invitation-only. An owner can also tick **Let people ask to
join** under **Settings**, in **Requests to join**. It is off until an owner
turns it on, including after an upgrade.

| Setting | Who can join |
| --- | --- |
| Off (the default) | Only people with an invitation link |
| On | People with an invitation link, at once; anyone else can ask, and an owner approves each request |

With it on, the sign-in and invitation pages link to **Ask to join** at
`/ask`. A request is a username, a password of at least 12 characters, and an
optional message to the owners of up to 500 characters, shown as plain text.
The account it makes can do nothing yet: signing in with it shows only "Your
request is waiting for an owner to approve it", with buttons to sign out or to
withdraw and delete the request. It is not listed among members, can't read
the timeline, posts, polls or profiles, and its API keys never work.

Owners see a count beside **Admin** on every page while requests wait, and
answer them at the top of **People**: the username, the message, when they
asked, and **Approve** or **Decline**. Folkweave sends no email. Approving
makes an ordinary member, never an owner, who can then sign in. Their entry on
People keeps the record: joined by request, their message, who approved it and
when. Declining deletes the account and frees the username. A request nobody
answers is deleted after 30 days. An invitation always lets someone in at once,
without approval, whether requests are on or off.

Two limits stop a flood of requests, and owners can change them under
**Requests to join** while Folkweave runs: how many requests may wait at once
(50 by default, 1 to 1000; at the limit the form says requests are paused) and
how many requests one network may send in an hour (5 by default, 1 to 60).

Waiting requesters carry a signed ticket instead of a session. Its key is
`join.key` in the data directory, made on first start. Losing it only means
waiting requesters sign in again.

To reset a password, run this as the account that owns the data directory. A
reset usually means the account may have been compromised, so it ends that
member's sessions and revokes their API keys in one step:

```sh
./dist/folkweave set-password --data-dir ./data --username member
```

## What Folkweave records

Metrics shows totals that Folkweave counts from the data it already holds:
members, suspended members, open invitations, posts, replies, photos, photo
storage, new posts in the past seven days, and database size. It also shows
the running version, backup status, and which optional connections are set up.

For site health, Folkweave counts requests per day for each kind of page, such
as `GET /posts/{id}`: how many, how many failed, how fast, and how much data
was sent. It also counts failed sign-ins, rate-limited attempts, and rejected
invitation links. These counts are kept for 90 days.

Folkweave does not record who signed in, who opened which post or photo, IP
addresses, or browsers. Upgrading deletes the sign-in and view records that
0.5.0 and 0.6.0 kept.

## Backups and exports

The server makes a verified backup every day under the data directory, and you
can make one by hand. [Backups and recovery](docs/automatic-backups.md) has the
commands and settings. Copy backups to another machine too. A member's export
holds only their own posts, photos, and replies.

## Development

```sh
make check
make test-race
make test-mutations
npm ci --prefix scripts/browser
make test-browser
```

Browser tests use `/usr/bin/chromium` when it exists. Set `CHROMIUM` to use a
different browser, or install Playwright's with
`cd scripts/browser && npx playwright install chromium`.

[Architecture](docs/architecture.md) · [HTTP API](docs/api.md) · [Mascot](docs/mascot.md)

## Support

You can [support Folkweave on Ko-fi](https://ko-fi.com/airencracken). It helps
maintain Folkweave and the other [Comfyware projects](https://comfyware.org/).

## License

AGPL-3.0-or-later. See [LICENSE](LICENSE). [THIRD_PARTY.md](THIRD_PARTY.md)
lists the bundled HTMX and Alpine releases with their licenses and checksums.
