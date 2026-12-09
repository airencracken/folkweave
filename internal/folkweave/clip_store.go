// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/image/draw"
)

const (
	posterWidth     = 960
	posterLimit     = 512 << 10
	posterTimeout   = 20 * time.Second
	posterReadLimit = 8 << 20
)

func addClips(ctx context.Context, tx *sql.Tx, postID int64, clips []Clip) error {
	for i, clip := range clips {
		id, err := newPhotoID()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO clips(id,post_id,position,kind,alt,size,width,height) VALUES(?,?,?,?,?,?,?,?)",
			id, postID, i, clip.Kind, clip.Alt, clip.Size, clip.Width, clip.Height); err != nil {
			return err
		}
		for seq, chunk := range clipChunks(clip.Data) {
			if _, err := tx.ExecContext(ctx, "INSERT INTO clip_chunks(clip_id,seq,data) VALUES(?,?,?)", id, seq, chunk); err != nil {
				return err
			}
		}
	}
	return nil
}

// clipListQuery lists the clips of the posts in a JSON array.
const clipListQuery = `SELECT post_id,id,kind,alt,size,width,height,poster IS NOT NULL FROM clips
 WHERE post_id IN (SELECT value FROM json_each(?)) ORDER BY post_id,position`

func (s *Store) clipLists(ctx context.Context, ids string) (map[int64][]Clip, error) {
	rows, err := s.db.QueryContext(ctx, clipListQuery, ids)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	clips := map[int64][]Clip{}
	for rows.Next() {
		var postID int64
		var clip Clip
		if err := rows.Scan(&postID, &clip.ID, &clip.Kind, &clip.Alt, &clip.Size, &clip.Width, &clip.Height, &clip.Poster); err != nil {
			return nil, err
		}
		clips[postID] = append(clips[postID], clip)
	}
	return clips, rows.Err()
}

// Clip returns a clip's details without its bytes.
func (s *Store) Clip(ctx context.Context, id string) (Clip, error) {
	var clip Clip
	err := s.db.QueryRowContext(ctx, "SELECT id,kind,alt,size,width,height,poster IS NOT NULL FROM clips WHERE id=?", id).
		Scan(&clip.ID, &clip.Kind, &clip.Alt, &clip.Size, &clip.Width, &clip.Height, &clip.Poster)
	return clip, err
}

// clipReader reads a stored clip one chunk at a time, so a range request or a
// paused video holds at most one chunk in memory.
type clipReader struct {
	ctx    context.Context
	db     *sql.DB
	id     string
	size   int64
	offset int64
	seq    int64
	chunk  []byte
}

func (s *Store) clipReader(ctx context.Context, clip Clip) *clipReader {
	return &clipReader{ctx: ctx, db: s.db, id: clip.ID, size: clip.Size, seq: -1}
}

func (r *clipReader) Read(p []byte) (int, error) {
	if r.offset >= r.size {
		return 0, io.EOF
	}
	seq := r.offset / clipChunkBytes
	if seq != r.seq {
		r.chunk = nil
		if err := r.db.QueryRowContext(r.ctx, "SELECT data FROM clip_chunks WHERE clip_id=? AND seq=?", r.id, seq).Scan(&r.chunk); err != nil {
			return 0, fmt.Errorf("read clip chunk: %w", err)
		}
		r.seq = seq
	}
	within := int(r.offset - seq*clipChunkBytes)
	if within >= len(r.chunk) {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, r.chunk[within:])
	r.offset += int64(n)
	return n, nil
}

func (r *clipReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.offset
	case io.SeekEnd:
		offset += r.size
	default:
		return 0, errors.New("invalid seek")
	}
	if offset < 0 {
		return 0, errors.New("negative position")
	}
	r.offset = offset
	return offset, nil
}

func validMediaID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

// clip serves a clip to signed-in members, with range requests so players
// can seek and fetch only what they show.
func (a *App) clip(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validMediaID(id) {
		http.NotFound(w, r)
		return
	}
	clip, err := a.store.Clip(r.Context(), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", clip.MIME())
	w.Header().Set("Content-Disposition", `inline; filename="clip`+clip.Extension()+`"`)
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", time.Time{}, a.store.clipReader(r.Context(), clip))
}

func (a *App) clipPoster(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validMediaID(id) {
		http.NotFound(w, r)
		return
	}
	var data []byte
	err := a.store.db.QueryRowContext(r.Context(), "SELECT poster FROM clips WHERE id=? AND poster IS NOT NULL", id).Scan(&data)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	_, _ = w.Write(data)
}

// posterMaker turns a clip file into the JPEG bytes of its first frame.
type posterMaker func(ctx context.Context, path, kind string) ([]byte, error)

// ffmpegPoster finds ffmpeg on the PATH. Without it clips have no poster.
func ffmpegPoster() posterMaker {
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil
	}
	return func(ctx context.Context, path, kind string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, posterTimeout)
		defer cancel()
		format := "matroska"
		if kind == "mp4" {
			format = "mp4"
		}
		// The container is already checked, the format is forced, and only
		// local files may be opened, so a clip can't point ffmpeg elsewhere.
		command := exec.CommandContext(ctx, binary, "-nostdin", "-hide_banner", "-loglevel", "error",
			"-protocol_whitelist", "file", "-f", format, "-i", path,
			"-map", "0:v:0", "-frames:v", "1", "-an", "-sn", "-dn", "-f", "image2pipe", "-c:v", "png", "pipe:1")
		var out bytes.Buffer
		command.Stdout = &limitedWriter{w: &out, left: posterReadLimit}
		command.Env = []string{}
		if err := command.Run(); err != nil {
			return nil, err
		}
		return out.Bytes(), nil
	}
}

type limitedWriter struct {
	w    io.Writer
	left int64
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		return 0, errors.New("poster output too large")
	}
	l.left -= int64(len(p))
	return l.w.Write(p)
}

// scheduleClipPosters makes posters for a new post's clips in the
// background, so sharing never waits for ffmpeg.
func (a *App) scheduleClipPosters(postID int64) {
	if a.posters == nil {
		return
	}
	if !a.background.start(func(ctx context.Context) { a.makeClipPosters(ctx, postID) }) {
		slog.Warn("skipped clip posters: too much background work", "post", postID)
	}
}

func (a *App) makeClipPosters(ctx context.Context, postID int64) {
	clips, err := a.store.clipLists(ctx, fmt.Sprintf("[%d]", postID))
	if err != nil {
		slog.Warn("list clips for posters", "post", postID, "error", err)
		return
	}
	for _, clip := range clips[postID] {
		if clip.Poster || ctx.Err() != nil {
			continue
		}
		poster, err := a.clipPosterBytes(ctx, clip)
		if err != nil {
			slog.Warn("make clip poster", "post", postID, "error", err)
			continue
		}
		if _, err := a.store.db.ExecContext(ctx, "UPDATE clips SET poster=? WHERE id=?", poster, clip.ID); err != nil {
			slog.Warn("save clip poster", "post", postID, "error", err)
		}
	}
}

func (a *App) clipPosterBytes(ctx context.Context, clip Clip) ([]byte, error) {
	file, err := os.CreateTemp("", "folkweave-clip-*"+clip.Extension())
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, copyErr := io.Copy(file, a.store.clipReader(ctx, clip))
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return nil, err
	}
	frame, err := a.posters(ctx, file.Name(), clip.Kind)
	if err != nil {
		return nil, err
	}
	return posterJPEG(frame)
}

// posterJPEG decodes ffmpeg's frame and saves it again as a small JPEG, so
// only pixels are kept.
func posterJPEG(data []byte) ([]byte, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 16384 || config.Height > 16384 || config.Width*config.Height > 40_000_000 {
		return nil, errors.New("the poster frame is not a usable image")
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("the poster frame is not a usable image")
	}
	width, height := config.Width, config.Height
	if width > posterWidth {
		width, height = posterWidth, max(1, config.Height*posterWidth/config.Width)
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(out, out.Bounds(), source, source.Bounds(), draw.Src, nil)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, out, &jpeg.Options{Quality: 80}); err != nil {
		return nil, err
	}
	if encoded.Len() > posterLimit {
		return nil, errors.New("the poster is too large")
	}
	return encoded.Bytes(), nil
}

func (s *Store) writeExportedClip(ctx context.Context, archive *zip.Writer, clip Clip) error {
	writer, err := archive.Create("clips/" + clip.ID + clip.Extension())
	if err != nil {
		return err
	}
	n, err := io.Copy(writer, s.clipReader(ctx, clip))
	if err == nil && n != clip.Size {
		err = errors.New("a clip is shorter than recorded")
	}
	return err
}
