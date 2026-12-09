# Video clips

A post can carry up to three short video clips. Open **Add video clips** in
the composer, choose WebM or MP4 files, and describe each one for people who
can't see it.

## Limits

- WebM (VP8, VP9 or AV1 video, Opus or Vorbis sound) or MP4 (H.264, HEVC or
  AV1 video, AAC or Opus sound). Folkweave reads the file to find out what it
  is; the name and the type the browser reports don't count.
- Up to 20 MiB per clip, up to 40 MiB of clips per post, and up to three clips.
- Clips count with photos toward a post's ten attachments.
- A clip must have a video track. Sound is optional.

QuickTime `.mov` files, Matroska files that aren't WebM, and clips with
subtitle, chapter-text, timecode or data tracks are refused. Most phones and
editors can export to MP4 or WebM with only video and sound.

## What Folkweave changes

Folkweave never converts a clip, so it looks and sounds exactly as shared, and
a large clip stays large. Before keeping it, Folkweave walks the whole file,
refuses anything it can't follow, and overwrites the metadata it finds in
place, so the clip still plays and seeks:

- WebM: tags, attachments, chapters, the title, track names, the date, and the
  names of the writing software.
- MP4: user data and metadata boxes (titles, comments, locations, camera
  details), XMP and other UUID boxes, unknown boxes, the encoder name in the
  video description, and creation and modification times.

Some encoders also write their name and settings into the video or sound
stream itself, such as x264's settings or an AAC encoder's version. Removing
those would mean re-encoding, so they stay. If that matters for a clip,
export it again before sharing.

## Playing

Clips play in the browser's own player, with its controls. Nothing downloads
until someone presses play (`preload="none"`), and players fetch only the
parts they show, so seeking in a long clip doesn't download all of it. Clips
are only served to signed-in members, and the page's security policy allows
media only from Folkweave itself.

## Posters

When `ffmpeg` is on the server's `PATH`, Folkweave saves the first frame of
each clip as a small JPEG poster, in the background after the post is shared.
It runs ffmpeg with the container format forced, local files only, an empty
environment, and a 20 second limit, then decodes and re-encodes the frame so
only pixels are kept. Without ffmpeg, clips show the player's own blank frame
until they play. The container images don't include ffmpeg, to keep them
small and to avoid parsing uploaded media with a large decoder; install it on
the host if you run the binary directly and want posters.

## Your data

- Removing a post removes its clips and posters.
- Your account archive includes your own clips under `clips/`, byte for byte
  as stored.
- Backups copy the whole database, so they include clips.
- Owners see the number of clips and their total size on **Instance metrics**.
- In the [API](api.md), each post has a `clips` array.
