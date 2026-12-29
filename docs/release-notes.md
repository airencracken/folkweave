# Folkweave release notes

Back up the stopped data directory before every upgrade, and keep that copy
until you are sure you will not go back. An older Folkweave cannot open a
database that a newer one has upgraded.

## 0.22.0

Owners now see a warning when automatic backups have stopped. It appears on
the timeline and says when the last good backup was made.
**Settings** explains why and gives the setting to change. Members never see it. One
failure that passes on the next try does not cause a warning.
See [automatic backups](automatic-backups.md).

A backup that is over a size limit or fills the disk now waits for the next
scheduled backup, a day later by default, instead of trying again every 15
minutes. Set `FOLKWEAVE_BACKUP_INTERVAL` to `0` to turn off automatic backups and
the warning.

The database is unchanged. This release uses Comfylib 0.22.0.

## 0.21.0

Connect Overlook to Folkweave from Overlook itself. Press **Connect** there,
check what it will be able to read, and enter your Folkweave password. There
is no key to copy. If you are signed out, you sign in first and come back to
the same page.

The connection is a read-only API key named after Overlook's address, and
counts toward your 10 keys. End it from Overlook, or revoke the key under
**Account**, in **API keys**.

Overlook's Today page can now show the replies waiting for you: who wrote
them, what they said, and a link to each. A reply leaves Today when you mark
**Replies** seen or answer it. Looking at Today marks nothing. Programs can read
the same list at [`GET /api/v1/for-you`](api.md#replies-waiting-for-you), with
the Read permission.

Overlook can also search Folkweave along with your other apps. It finds what
your Search page finds: posts, events, replies and photo descriptions. Programs
use [`GET /api/v1/search`](api.md#search), with the Read permission. Folkweave
keeps no record of what you search for.

Overlook's Sunday paper can show what was posted during the week. Programs use
[`GET /api/v1/shared`](api.md#posts-from-a-stretch-of-time), with the Read
permission.

Connecting needs HTTPS, or both apps on the same machine. `FOLKWEAVE_HOME_HTTP=true`
also allows plain HTTP at private IP addresses, unencrypted, and can list names
and other ranges; it is off by default. See [plain HTTP on a home network](suite.md#plain-http-on-a-home-network).

Forms, sign-in included, now work over plain HTTP at a network address. Browsers
hid the origin that the cross-site check needs.

This release uses Comfylib 0.21.0. Back up the data directory before upgrading.
The database schema is unchanged.

## 0.20.0

The timeline opens on people's posts. **Something to share?** is one line
that opens into the full form when you choose it, and opens by itself when a
shared link has filled it in.

On a phone, the header is one row with the name, **Jump to** and **Account**
over a second row of links you swipe. It used to take up to a third of the
screen. Wide screens look the same.

This release uses Comfylib 0.20.0. Back up the data directory before upgrading.
The database schema is unchanged.

## 0.19.0

Reach Catch up, On this day, saved posts and replies from connected apps.
Filter invitations to open links and page through older invitations.

Press Ctrl K or Command K to open **Jump to**. With connected apps, type
`@` to browse shortcuts or enter a search and choose its destination.
Typing stays local. Only the app you choose receives the search.

This release uses Comfylib 0.19.0. Back up the data directory before upgrading.

## 0.18.0

Owners can let people ask to join. Folkweave stays invitation-only until an owner ticks **Let people ask to join** under **Settings**, in **Requests to join**; upgrading leaves it off. With it on, the sign-in and invitation pages link to **Ask to join**, where someone without an invitation chooses a username and password and writes a short message to the owners. Their account can do nothing until an owner approves it: signing in shows only a page saying the request is waiting, with buttons to sign out or withdraw it. It is never listed among members and can't read the timeline, posts, polls or profiles, and API keys never work for it. A count beside **Admin** shows owners how many requests wait, and **People** lists them with **Approve** and **Decline**. Approving makes an ordinary member and keeps a record on their People entry of their message and who approved them; declining deletes the account. Requests nobody answers are deleted after 30 days, and invitations still let people in at once. Owners can change how many requests may wait at once (50 by default) and how many one network may send an hour (5 by default). Folkweave sends no email about requests. See [who can join](../README.md#who-can-join).

Back up your data directory before upgrading. Schema 12 adds the request columns to accounts and the requests setting and limits to the group settings; existing accounts stay members. On first start Folkweave makes `join.key` in the data directory to sign the waiting page's tickets.

This release uses Comfylib 0.18.0 and its OIDC module 0.1.1, and its binaries are built with Go 1.27.5.

## 0.17.0

Paste an Imvault album share link into a post and Folkweave shows the album's cover, title, and size as a card. The card lasts as long as the link: once the link expires or its owner revokes it, the post shows the plain link again and Folkweave deletes its copy. Folkweave fetches the card in the background, so sharing never waits for Imvault, and an edit made while a card is being fetched always wins. This needs Imvault in `FOLKWEAVE_APPS`; see [Comfyware connections](suite.md#imvault-album-cards).

Share up to three short WebM or MP4 video clips in a post, up to 20 MiB each and 40 MiB together. Clips are kept as shared, without converting them, after Folkweave removes the titles, dates, locations and other metadata it can find. They load only when someone presses play, and seeking fetches only what is shown. When ffmpeg is installed, each clip gets a poster from its first frame; the container images don't include it. See [video clips](clips.md).

Ask the group a question with a poll: two to ten answers, single or multiple choice, and an optional closing time in your time zone. Members can change their vote until the poll closes, and the person who asked or an owner can close it early. Results show counts, percentages, and who chose what, because votes are not anonymous. Voting works without JavaScript and refreshes in place with it. See [polls](polls.md).

Other apps can start a post for you: `/share?text=...&url=...` fills in the composer, and you check it and press Share. Imvault's Share to Folkweave uses it. If you aren't signed in, you sign in first and the draft is waiting afterwards. See [Comfyware connections](suite.md#share-to-folkweave).

Create read-only API keys for your own tools under Account, in API keys, by entering your current password. A key reads what you can read, sent as `Authorization: Bearer`, and nothing else: it can't open pages, post, reply, or vote. Keys use the shared Comfyware scope rules, show once, and stop working when you revoke them, when an owner resets your password with `set-password`, or when an owner suspends you. See the [API](api.md).

`GET /api/v1/timeline` gives dashboard widgets, such as Overlook's, a short summary of the newest posts: one line of text, counts, and one preview photo each. See the [API](api.md#timeline-summary).

Search's From and Through dates now work. They compared post times in the wrong unit, so Through hid every post and From kept every post.

The timeline, Saved, Catch up, On this day, and people's pages load a page of posts with a fixed number of database queries instead of two more per post, and On this day reads only the matching days instead of every post. With 10,000 posts and 30,000 replies, On this day went from about 30 ms to under 2 ms. Run `make test-scale` to measure a large group yourself.

Checks for changes to Folkweave run as parallel jobs, with the mutation tests split in two, and every action they use is pinned to a commit. `make check` now confirms every mutation test still points at real code before the slower runs.

Back up your data directory before upgrading. Startup upgrades the database through five schemas: Schema 7 stores album cards. Schema 8 adds indexes for photo lists and post dates. Schema 9 stores polls and votes. Schema 10 stores video clips. Schema 11 stores API keys.

A post with clips can be up to 91 MiB. If a reverse proxy sits in front of Folkweave, raise its request body limit to match: `client_max_body_size 91m;` for nginx or `LimitRequestBody 95420416` for Apache, as in the examples in `deploy/`. To show Imvault album cards, add Imvault to `FOLKWEAVE_APPS`. No other settings change.

This release uses Comfylib 0.15.1 and is built with Go 1.27.5, which fixes the standard library vulnerabilities GO-2026-7037, GO-2026-7038, GO-2026-7039, GO-2026-7049, GO-2026-7051 and GO-2026-7052. It updates go-jose to 4.1.6 and golang.org/x/crypto to 0.60.0 for reported vulnerabilities, including ones reachable through ComfySSO sign-in. To build from source, use Go 1.26.12 or later on 1.26, or 1.27.5 or later on 1.27.

## 0.16.0

Share dates, times, and places in timeline posts. Members can RSVP, download an event as a calendar file, or subscribe to their private events calendar. Event details follow the post’s audience.

Back up your data directory before upgrading. Schema 6 stores events and RSVPs.

This release uses Comfylib 0.13.0.

## 0.15.0

Open On this day to see posts and photos from the same calendar date in previous years.

Search your saved discussions by text, author, date, and content type, and filter the reply inbox to new activity.

## 0.14.0

Owners can choose how long an invitation lasts. The default is seven days. Leave the expiry blank or enter zero to keep the invitation available until it is used or revoked. Existing links keep their original expiry.

This release uses Comfylib 0.12.0.

## 0.13.0

Owners can pin posts to the timeline so useful information stays near the top. Existing audience rules still apply to pinned posts.

Optional ComfySSO sign-in can link an existing Folkweave account through the browser. This release uses Comfylib 0.11.0.

Back up the stopped data directory before upgrading. Schema 5 adds timeline pins.

## 0.12.1

Return from a post to the item you opened from the timeline, Saved, Catch up, Search, Replies, or a member’s profile. The return keeps the list’s filters and page. Works with JavaScript off.

This release uses Comfylib 0.10.0 and keeps the existing database schema.

## 0.12.0

Filter **Search** by author, date range, and content type. You can use the filters with a keyword or on their own. Dates include both endpoints and use UTC.

This release keeps the existing database schema.

## 0.11.0

- **Catch up** shows a finite batch of posts from your private bookmark,
  oldest first. Use **Mark caught up** to move your bookmark. When you mark
  a page, the next page keeps the same endpoint.
- **Replies** collects responses to your posts and new replies in
  conversations you follow. Open any reply in its original thread and use
  **Mark replies seen** when you’re done.
- Follow or unfollow a conversation on its post. Catch up, following,
  and the reply inbox work with JavaScript off.

Startup migrates to schema 4. It adds private bookmarks, inbox state,
and follows. Keep a backup from before the upgrade in case you roll back.

## 0.10.0

- Optional authenticator-app sign-in is available on the account page after
  the operator sets `FOLKWEAVE_TOTP_KEY`. Members can enroll, save recovery
  codes, and choose whether to use the feature.
- An enrolled account needs an authenticator or recovery code after password
  or community sign-in. Enabling it signs out the account's other sessions.

Back up the data directory before upgrading. This release adds a database
migration for encrypted authenticator secrets and sign-in challenges.

## 0.9.0

- Open any photo in a post and use **Previous photo** and **Next photo** to
  browse them in order. **Back to post** returns you to the conversation.
- Search for text in posts, replies, and photo descriptions. Results link to
  the matching post, reply, or photo.
- Run `folkweave demo --read-only` to browse a fictional group and try search
  without signing in. The demo uses a separate temporary database and can be
  hosted on its own domain.

### For operators

- Upgrading from 0.8.0 requires no database migration.

## 0.8.0

- Repost another member's post or reply to the timeline with a link to the original.
- Share up to ten photos with a post.
- Delete a post from its **More** menu after confirming.

### For operators

- Startup migrates the database and rewrites the photo and preview tables. Back
  up the data directory and allow disk space for the rewrite.
- Raise any reverse proxy request body limit for Folkweave to 51 MiB.

## 0.7.3

- Account downloads include all listed photos or report an error. Archive preparation runs one export at a time.
- Uses Comfylib 0.7.3. No database migration is needed.

## 0.7.2

- Color palettes change colors without changing Folkweave's fonts or heading weights.
- Uses Comfylib 0.7.2. No database migration is needed.

## 0.7.1

- Photo uploads accept up to 5 MiB again, and sizes are shown in MiB.

### For operators

- Built with Comfylib 0.7.1.

## 0.7.0

- Owners reach everything from **Admin**: Settings, Invitations, and Metrics.
  The **Account** menu holds your account, the theme, colors, and Sign out.
- Choose System, Light, or Dark, and a color palette, from the **Account**
  menu. Owners set the site colors under **Admin**, in Settings. Sage is the
  default.
- **Times and dates** has its own panel on the Account page.
- Posts no longer repeat "Everyone here" under each one.
- Error pages and messages use plain words.
- The invitation link has a Copy link button.
- Metrics shows site health: requests, errors, response times, and data sent
  for each kind of page, plus failed sign-ins, rate-limited attempts, and
  rejected invitation links. Folkweave no longer records who signed in or who
  opened which post or photo.
- Admin pages use Folkweave's colors, type, and corners.

### For operators

- Startup deletes the sign-in and view records kept by 0.5.0 and 0.6.0, adds
  tables for site health counts, and adds a site palette setting. Back up first.
- Photo uploads are limited to 5,000,000 bytes, down from 5 MiB (5,242,880).
- API errors are JSON with `status` and `error`, instead of plain text.
- Owners see a short backup summary. The full error is in the server log.
- Help lists `--data-dir`. `--data` and `init` still work but are no longer
  listed.
- Built with Comfylib 0.7.0.

## 0.6.0

- Pick a display timezone under **Account**, in **Times and dates**. Search for
  a city or enter a name such as `America/Los_Angeles`, then select **Save
  timezone**. UTC is the default.
- Your choice follows your account to every device.
- With JavaScript on, **Use this device's timezone** fills in the field for
  you. Saving is always your choice.
- Dates on every page follow your choice.

### For operators

- Startup adds a table for display preferences.
- Stored timestamps and API responses stay in UTC.

## 0.5.0

- The owner Metrics page uses the same layout as the other Comfyware apps.
- This release recorded sign-ins and post and photo opens for owners to see.
  The next release removes these records.

### For operators

- Startup adds tables for the sign-in and view records.

## 0.4.0

- Owners get a Metrics page with member, content, and storage totals, backup
  status, and the optional connections that are set up. It works without
  JavaScript.

### For operators

- Sign-in rate limits use shared Comfylib code and keep the same limits.
- No database changes.

## 0.3.4

- Owners see **Admin** in the main navigation.

### For operators

- Release checks run on fresh CI runners.
- No database changes.

## 0.3.3

### For operators

- Source builds report the right version. 0.3.2 built from source reported 0.3.1.

## 0.3.2

### For operators

- The Apps menu, community sign-in, and shared styles come from published
  Comfylib 0.3.0 and its OIDC module 0.1.0.
- Release, container, and configuration checks run from the pinned Comfylib.
- No database changes.

## 0.3.1

### For operators

- OpenRC and Docker Compose pass the Apps menu and community sign-in settings
  through to Folkweave.

## 0.3.0

- An optional Apps menu links to your other Comfyware apps.
- Optional community sign-in with OpenID Connect. Link it from **Account**
  after signing in with your password. Folkweave never creates or links an
  account by matching an email address.
- Photos load faster: the timeline uses cached 320, 640, and 960 pixel copies.

### For operators

- Source builds need Go 1.26.11 or later. golang.org/x/crypto is updated to
  v0.59.0.
- Startup adds a table for cached photo copies. Community sign-in adds a table
  for linked identities when you set it up.
- See [Comfyware connections](suite.md) for settings.

## 0.2.1

### For operators

- Service configuration files use `KEY="value"` for every setting. Existing
  files keep working.

## 0.2.0

- Create the first owner in the browser with `folkweave setup`.
- `create-owner` and `set-password` ask for the password twice without echoing
  it, and accept `--password-stdin`, `--password-file`, and `--data-dir`.
  Changing a password signs that account out everywhere.

## 0.1.1

- `folkweave create-owner --username NAME` creates the first owner or adds
  another one without changing the group's settings.

### For operators

- OpenRC passes plain `KEY=value` settings to the service without `export`.

## 0.1.0

The first public release.

- Invite-only accounts, a newest-first timeline, posts with up to four photos,
  replies, profiles, and saved posts.
- Resized, private photos. Folkweave does not keep originals.
- Account exports and owner removal of posts and replies.
- Daily verified backups, restore, and password recovery.
- Linux amd64 and arm64 archives, Debian packages, container images, and a
  Gentoo overlay package.
