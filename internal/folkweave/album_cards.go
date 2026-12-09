// SPDX-License-Identifier: AGPL-3.0-or-later
package folkweave

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // Imvault thumbnails are JPEG or PNG; GIF costs nothing to accept.
	"image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
	"golang.org/x/image/draw"
)

// Album cards turn an Imvault album share link in a post into a small collage.
//
// Folkweave only ever contacts the Imvault address an operator configured in
// FOLKWEAVE_APPS, never an address taken from a post or from Imvault's reply:
// a tile URL in the summary contributes only its path. What it fetches is
// copied, re-encoded, and served from Folkweave itself, so members' browsers
// never contact Imvault and the content security policy stays same-origin.
// The copy lasts no longer than the link: it is hidden once the link expires,
// deleted by the next sweep, and dropped as soon as Imvault stops honouring it.
const (
	albumCardTimeout    = 5 * time.Second
	albumSummaryLimit   = 64 << 10
	albumTileFetchLimit = 4 << 20
	albumTileStoreLimit = 512 << 10
	albumTileWidth      = 480
	albumTileMaxSide    = 6000
	albumCardTitleLimit = 200
	// albumCardRecheck is how stale a card may be before the sweep asks
	// Imvault again, which is how a revoked link disappears.
	albumCardRecheck = time.Hour
	albumCardSweep   = 10 * time.Minute
)

// AlbumCard is the stored copy of what an Imvault share link showed.
type AlbumCard struct {
	URL       string    `json:"url"`
	Title     string    `json:"title"`
	FileCount int       `json:"file_count"`
	ExpiresAt time.Time `json:"expires_at"`
	Tiles     int       `json:"-"`
	PostID    int64     `json:"-"`
}

// Collage draws the card's cover with the shared Comfyware collage.
func (c AlbumCard) Collage() ui.Collage {
	tiles := make([]string, c.Tiles)
	for i := range tiles {
		tiles[i] = fmt.Sprintf("/posts/%d/album/%d", c.PostID, i)
	}
	return ui.NewCollage(tiles, c.FileCount, "No photos yet")
}

// albumSource is the configured Imvault, if there is one.
type albumSource struct {
	origin *url.URL
	client *http.Client
	now    func() time.Time
}

// imvaultSource reads the Imvault entry of the Apps menu configuration. No
// entry means album links stay plain links.
func imvaultSource(raw string) (*albumSource, error) {
	apps, err := suite.ParseApps(raw)
	if err != nil {
		return nil, err
	}
	for _, app := range apps {
		if app.ID != "imvault" {
			continue
		}
		origin, err := url.Parse(app.URL)
		if err != nil {
			return nil, err
		}
		origin.Path = strings.TrimRight(origin.Path, "/")
		return newAlbumSource(origin), nil
	}
	return nil, nil
}

func newAlbumSource(origin *url.URL) *albumSource {
	dialer := &net.Dialer{Timeout: albumCardTimeout}
	transport := &http.Transport{
		Proxy:                  nil,
		DialContext:            dialer.DialContext,
		TLSHandshakeTimeout:    albumCardTimeout,
		ResponseHeaderTimeout:  albumCardTimeout,
		MaxResponseHeaderBytes: 16 << 10,
		MaxIdleConns:           2,
		IdleConnTimeout:        time.Minute,
	}
	return &albumSource{
		origin: origin,
		now:    time.Now,
		client: &http.Client{
			Transport: transport,
			Timeout:   albumCardTimeout,
			// A redirect could point anywhere; an album link never needs one.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// shareCode finds the first link in body to an album on the configured
// Imvault, returning the URL as written and its share code.
func (s *albumSource) shareCode(body string) (string, string, bool) {
	if s == nil {
		return "", "", false
	}
	for _, raw := range webURL.FindAllString(body, -1) {
		clean := strings.TrimRight(raw, ".,;!?)")
		u, err := url.Parse(clean)
		if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.EqualFold(u.Scheme, s.origin.Scheme) || !strings.EqualFold(u.Host, s.origin.Host) {
			continue
		}
		code, ok := strings.CutPrefix(u.EscapedPath(), s.origin.EscapedPath()+"/s/")
		if !ok || strings.Contains(code, "/") {
			continue
		}
		if _, ok := token.SplitPrefixed("shr", code); ok {
			return clean, code, true
		}
	}
	return "", "", false
}

var errAlbumGone = errors.New("the album link no longer works")

type albumSummary struct {
	Description string   `json:"description"`
	ExpiresAt   string   `json:"expires_at"`
	FileCount   int      `json:"file_count"`
	More        int      `json:"more"`
	Tiles       []string `json:"tiles"`
	Title       string   `json:"title"`
	URL         string   `json:"url"`
}

// fetch asks Imvault for the link's summary and cover tiles. errAlbumGone
// means Imvault answered that the link does not work, which is different from
// Imvault being unreachable.
func (s *albumSource) fetch(ctx context.Context, link, code string) (AlbumCard, [][]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, albumCardTimeout)
	defer cancel()
	base := s.origin.EscapedPath() + "/s/" + code
	data, contentType, err := s.get(ctx, base+"/summary", albumSummaryLimit)
	if err != nil {
		return AlbumCard{}, nil, err
	}
	if media, _, err := mime.ParseMediaType(contentType); err != nil || media != "application/json" {
		return AlbumCard{}, nil, errors.New("the album summary is not JSON")
	}
	var summary albumSummary
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&summary); err != nil || decoder.Decode(new(any)) != io.EOF {
		return AlbumCard{}, nil, errors.New("the album summary is malformed")
	}
	expires, err := time.Parse(time.RFC3339, summary.ExpiresAt)
	if err != nil || !expires.After(s.now()) {
		return AlbumCard{}, nil, errAlbumGone
	}
	title := cardText(summary.Title, albumCardTitleLimit)
	if title == "" {
		title = "Shared album"
	}
	if summary.FileCount < 0 || len(summary.Tiles) > ui.CollageMaxTiles {
		return AlbumCard{}, nil, errors.New("the album summary is out of range")
	}
	card := AlbumCard{URL: link, Title: title, FileCount: summary.FileCount, ExpiresAt: expires.UTC()}
	var tiles [][]byte
	for _, raw := range summary.Tiles {
		path, ok := tilePath(raw, base)
		if !ok {
			return AlbumCard{}, nil, errors.New("the album summary names an unexpected tile")
		}
		data, _, err := s.get(ctx, path, albumTileFetchLimit)
		if err != nil {
			return AlbumCard{}, nil, err
		}
		tile, err := copyAlbumTile(data)
		if err != nil {
			return AlbumCard{}, nil, err
		}
		tiles = append(tiles, tile)
	}
	card.Tiles = len(tiles)
	return card, tiles, nil
}

// tilePath keeps only the path of a tile URL, and only if it is one of this
// link's thumbnails. The host in the reply is never used, and neither is the
// query: Imvault adds a cache-busting version there that Folkweave has no use
// for, since it re-encodes and keeps its own copy.
func tilePath(raw, base string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.User != nil {
		return "", false
	}
	rest, ok := strings.CutPrefix(u.EscapedPath(), base+"/f/")
	if !ok {
		return "", false
	}
	id, ok := strings.CutSuffix(rest, "/thumb")
	if !ok || id == "" || len(id) > 64 || strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		return "", false
	}
	return base + "/f/" + id + "/thumb", true
}

func (s *albumSource) get(ctx context.Context, path string, limit int64) ([]byte, string, error) {
	target := url.URL{Scheme: s.origin.Scheme, Host: s.origin.Host, Path: path}
	if unescaped, err := url.PathUnescape(path); err == nil {
		target.Path, target.RawPath = unescaped, path
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, "", err
	}
	request.Header.Set("User-Agent", "Folkweave album cards")
	response, err := s.client.Do(request)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = response.Body.Close() }()
	switch {
	case response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone:
		return nil, "", errAlbumGone
	case response.StatusCode != http.StatusOK:
		return nil, "", fmt.Errorf("imvault answered %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > limit {
		return nil, "", errors.New("the reply from imvault was too large")
	}
	return data, response.Header.Get("Content-Type"), nil
}

// copyAlbumTile decodes a thumbnail and re-encodes it as a small JPEG, so nothing
// but pixels survives the copy.
func copyAlbumTile(data []byte) ([]byte, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > albumTileMaxSide || config.Height > albumTileMaxSide {
		return nil, errors.New("an album tile is not a usable image")
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("an album tile is not a usable image")
	}
	width, height := config.Width, config.Height
	if width > albumTileWidth {
		width, height = albumTileWidth, max(1, config.Height*albumTileWidth/config.Width)
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(out, out.Bounds(), source, source.Bounds(), draw.Src, nil)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, out, &jpeg.Options{Quality: 80}); err != nil {
		return nil, err
	}
	if encoded.Len() > albumTileStoreLimit {
		return nil, errors.New("an album tile is too large")
	}
	return encoded.Bytes(), nil
}

// cardText keeps printable text, trimmed to limit characters.
func cardText(value string, limit int) string {
	if !utf8.ValidString(value) {
		value = strings.ToValidUTF8(value, "")
	}
	value = strings.Join(strings.FieldsFunc(value, func(r rune) bool {
		return r < 0x20 || r == 0x7f || r == ' ' || r == ' ' || r == ' ' || r >= 0x80 && r <= 0x9f
	}), " ")
	if runes := []rune(value); len(runes) > limit {
		value = strings.TrimSpace(string(runes[:limit]))
	}
	return value
}

// SaveAlbumCard replaces a post's card in one transaction, so a reader never
// sees a card with another version's tiles.
func (s *Store) SaveAlbumCard(ctx context.Context, postID int64, card AlbumCard, tiles [][]byte, now time.Time) error {
	if len(tiles) > ui.CollageMaxTiles || card.URL == "" || card.Title == "" || !card.ExpiresAt.After(now) {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "DELETE FROM album_cards WHERE post_id=?", postID); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO album_cards(post_id,url,title,file_count,expires_at,checked_at)
 SELECT id,?,?,?,?,? FROM posts WHERE id=? AND repost_kind IS NULL`, card.URL, card.Title, card.FileCount, card.ExpiresAt.UnixMilli(), now.UnixMilli(), postID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return sql.ErrNoRows
	}
	for i, tile := range tiles {
		if _, err := tx.ExecContext(ctx, "INSERT INTO album_card_tiles(post_id,position,data) VALUES(?,?,?)", postID, i, tile); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteAlbumCard removes a post's card and its copied tiles.
func (s *Store) DeleteAlbumCard(ctx context.Context, postID int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM album_cards WHERE post_id=?", postID)
	return err
}

// albumCard returns a post's card while its link still works.
func (s *Store) albumCard(ctx context.Context, postID int64, now time.Time) (*AlbumCard, error) {
	cards, err := s.albumCards(ctx, fmt.Sprintf("[%d]", postID), now)
	return cards[postID], err
}

// albumCards returns the working cards of the posts in ids, a JSON array.
func (s *Store) albumCards(ctx context.Context, ids string, now time.Time) (map[int64]*AlbumCard, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.post_id,c.url,c.title,c.file_count,c.expires_at,
 (SELECT count(*) FROM album_card_tiles t WHERE t.post_id=c.post_id)
 FROM album_cards c WHERE c.post_id IN (SELECT value FROM json_each(?)) AND c.expires_at>?`, ids, now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	cards := map[int64]*AlbumCard{}
	for rows.Next() {
		card := AlbumCard{}
		var expires int64
		if err := rows.Scan(&card.PostID, &card.URL, &card.Title, &card.FileCount, &expires, &card.Tiles); err != nil {
			return nil, err
		}
		card.ExpiresAt = time.UnixMilli(expires).UTC()
		cards[card.PostID] = &card
	}
	return cards, rows.Err()
}

// AlbumTile returns one copied tile while its card's link still works.
func (s *Store) AlbumTile(ctx context.Context, postID int64, position int, now time.Time) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT t.data FROM album_card_tiles t JOIN album_cards c ON c.post_id=t.post_id
 WHERE t.post_id=? AND t.position=? AND c.expires_at>?`, postID, position, now.UnixMilli()).Scan(&data)
	return data, err
}

// expireAlbumCards deletes cards whose links have expired.
func (s *Store) expireAlbumCards(ctx context.Context, now time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, "DELETE FROM album_cards WHERE expires_at<=?", now.UnixMilli())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

type staleAlbumCard struct {
	postID int64
	url    string
}

// staleAlbumCards lists cards that have not been confirmed recently.
func (s *Store) staleAlbumCards(ctx context.Context, before time.Time, limit int) ([]staleAlbumCard, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT post_id,url FROM album_cards WHERE checked_at<? ORDER BY checked_at LIMIT ?", before.UnixMilli(), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var stale []staleAlbumCard
	for rows.Next() {
		var card staleAlbumCard
		if err := rows.Scan(&card.postID, &card.url); err != nil {
			return nil, err
		}
		stale = append(stale, card)
	}
	return stale, rows.Err()
}

// refreshAlbumCard makes a post's card match its text: a card for the first
// album link on the configured Imvault, or none. A failure to reach Imvault
// keeps whatever card the post had; a link Imvault refuses removes it.
func (a *App) refreshAlbumCard(ctx context.Context, postID int64, body string) {
	link, code, ok := a.albums.shareCode(body)
	if !ok {
		if err := a.store.DeleteAlbumCard(ctx, postID); err != nil {
			slog.Warn("remove album card", "post", postID, "error", err)
		}
		return
	}
	a.updateAlbumCard(ctx, postID, link, code)
}

func (a *App) updateAlbumCard(ctx context.Context, postID int64, link, code string) {
	card, tiles, err := a.albums.fetch(ctx, link, code)
	switch {
	case errors.Is(err, errAlbumGone):
		if err := a.store.DeleteAlbumCard(ctx, postID); err != nil {
			slog.Warn("remove album card", "post", postID, "error", err)
		}
	case err != nil:
		// Never log the link: it is a credential for the album.
		slog.Warn("fetch album card", "post", postID, "error", err)
	default:
		if err := a.store.SaveAlbumCard(ctx, postID, card, tiles, a.albums.now()); err != nil && !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("save album card", "post", postID, "error", err)
		}
	}
}

// SweepAlbumCards deletes expired cards and asks Imvault again about cards
// not confirmed in the last hour, so a revoked link's copy goes away.
func (a *App) SweepAlbumCards(ctx context.Context) error {
	if _, err := a.store.expireAlbumCards(ctx, time.Now()); err != nil {
		return err
	}
	if a.albums == nil {
		// Imvault is no longer configured, so nothing can be confirmed.
		_, err := a.store.db.ExecContext(ctx, "DELETE FROM album_cards")
		return err
	}
	stale, err := a.store.staleAlbumCards(ctx, a.albums.now().Add(-albumCardRecheck), 50)
	if err != nil {
		return err
	}
	for _, card := range stale {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		link, code, ok := a.albums.shareCode(card.url)
		if !ok {
			if err := a.store.DeleteAlbumCard(ctx, card.postID); err != nil {
				return err
			}
			continue
		}
		a.updateAlbumCard(ctx, card.postID, link, code)
	}
	return nil
}

// RunAlbumCardSweeps sweeps album cards until ctx ends.
func (a *App) RunAlbumCardSweeps(ctx context.Context) {
	ticker := time.NewTicker(albumCardSweep)
	defer ticker.Stop()
	for {
		if err := a.SweepAlbumCards(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("sweep album cards", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// albumTile serves a copied cover tile to signed-in members.
func (a *App) albumTile(w http.ResponseWriter, r *http.Request) {
	id, err := routeID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	position, err := strconv.Atoi(r.PathValue("tile"))
	if err != nil || position < 0 || position >= ui.CollageMaxTiles || r.PathValue("tile") != strconv.Itoa(position) {
		http.NotFound(w, r)
		return
	}
	data, err := a.store.AlbumTile(r.Context(), id, position, time.Now())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		a.fail(w, r, err)
		return
	}
	// The link can be revoked at any moment, so a copy is never kept.
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}
