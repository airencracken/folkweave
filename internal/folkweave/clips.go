// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/airencracken/comfylib/ui"
)

// Video clips are stored as uploaded: Folkweave never transcodes. It accepts
// only WebM and MP4, recognised by their contents rather than their names, and
// walks the whole container before keeping a byte. Metadata it can find is
// overwritten in place, so offsets inside the file stay valid: WebM tags,
// attachments, chapters, titles, track names, dates and the names of the
// writing software become Void elements;
// MP4 user data, metadata, UUID and unknown boxes become zero-filled free
// boxes, creation and modification times are zeroed, and the encoder name in
// each video sample entry is blanked. Encoder settings that some encoders
// write into the video stream itself are left alone. A clip with a
// subtitle, timecode or data track is refused, because those carry their
// payload inside the media data, where it can't be removed without rewriting
// the file.
const (
	// MaxClipBytes is the cap per clip, MaxClips the number per post, and
	// MaxPostClipBytes the cap on all of a post's clips together.
	MaxClipBytes     = 20 << 20
	MaxClips         = 3
	MaxPostClipBytes = 40 << 20
	clipChunkBytes   = 256 << 10
)

// Clip is a video clip in a post.
type Clip struct {
	ID     string `json:"id"`
	Alt    string `json:"alt"`
	Kind   string `json:"kind"`
	Size   int64  `json:"size"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	Poster bool   `json:"poster"`
	Data   []byte `json:"-"`
}

func (c Clip) URL() string       { return "/clips/" + c.ID }
func (c Clip) PosterURL() string { return "/clips/" + c.ID + "/poster" }

// MIME is the clip's media type.
func (c Clip) MIME() string { return "video/" + c.Kind }

// Extension is the file name extension used in exports and downloads.
func (c Clip) Extension() string { return "." + c.Kind }

var (
	errClipFormat   = errors.New("choose WebM or MP4 video clips")
	errClipTrack    = errors.New("this clip has a subtitle, timecode or data track that Folkweave can't remove; export it again with only video and sound")
	errClipCodec    = errors.New("this clip uses a video or sound format browsers can't play; export it as WebM (VP8, VP9 or AV1) or MP4 (H.264, HEVC or AV1)")
	errClipNoVideo  = errors.New("this clip has no video track")
	errClipTooLarge = errors.New("choose clips up to " + ui.Size(MaxClipBytes) + " each")
)

// NormalizeClip checks that data is a WebM or MP4 clip and returns it with
// its metadata overwritten. The input is not modified.
func NormalizeClip(data []byte, alt string) (Clip, error) {
	if !validText(alt, 1000, false) {
		return Clip{}, errors.New("describe each clip in up to 1,000 characters")
	}
	if len(data) == 0 {
		return Clip{}, errClipFormat
	}
	if len(data) > MaxClipBytes {
		return Clip{}, errClipTooLarge
	}
	out := bytes.Clone(data)
	clip := Clip{Alt: alt, Size: int64(len(out)), Data: out}
	var err error
	switch {
	case bytes.HasPrefix(out, []byte{0x1a, 0x45, 0xdf, 0xa3}):
		clip.Kind = "webm"
		clip.Width, clip.Height, err = cleanWebM(out)
	case len(out) >= 8 && string(out[4:8]) == "ftyp":
		clip.Kind = "mp4"
		clip.Width, clip.Height, err = cleanMP4(out)
	default:
		err = errClipFormat
	}
	if err != nil {
		return Clip{}, err
	}
	return clip, nil
}

// --- WebM ---

const (
	ebmlHeader      = 0x1a45dfa3
	ebmlDocType     = 0x4282
	ebmlVoid        = 0xec
	webmSegment     = 0x18538067
	webmSeekHead    = 0x114d9b74
	webmSeek        = 0x4dbb
	webmSeekID      = 0x53ab
	webmInfo        = 0x1549a966
	webmTitle       = 0x7ba9
	webmDateUTC     = 0x4461
	webmMuxingApp   = 0x4d80
	webmWritingApp  = 0x5741
	webmTracks      = 0x1654ae6b
	webmTrackEntry  = 0xae
	webmTrackType   = 0x83
	webmCodecID     = 0x86
	webmTrackName   = 0x536e
	webmVideo       = 0xe0
	webmPixelWidth  = 0xb0
	webmPixelHeight = 0xba
	webmCluster     = 0x1f43b675
	webmCues        = 0x1c53bb6b
	webmChapters    = 0x1043a770
	webmTags        = 0x1254c367
	webmAttachments = 0x1941a469
	webmCRC         = 0xbf
)

// webmRemoved are Segment children overwritten wherever they appear.
var webmRemoved = map[uint64]bool{webmTags: true, webmAttachments: true, webmChapters: true}

var webmSegmentChildren = map[uint64]bool{webmSeekHead: true, webmInfo: true, webmTracks: true, webmCluster: true, webmCues: true,
	webmChapters: true, webmTags: true, webmAttachments: true, ebmlVoid: true, webmCRC: true}

// webmBoundaries end a cluster written without a size. Void and CRC-32 are
// left out because they also appear inside clusters.
var webmBoundaries = map[uint64]bool{webmSeekHead: true, webmInfo: true, webmTracks: true, webmCluster: true, webmCues: true,
	webmChapters: true, webmTags: true, webmAttachments: true}

type ebmlElement struct {
	id               uint64
	start, data, end int // element start, payload start, payload end
	unknownSize      bool
}

// readVint reads an EBML variable-length integer. keepMarker is for IDs.
func readVint(b []byte, at int, keepMarker bool) (uint64, int, bool) {
	if at >= len(b) || b[at] == 0 {
		return 0, 0, false
	}
	length := 1
	for mask := byte(0x80); b[at]&mask == 0; mask >>= 1 {
		length++
	}
	if length > 8 || at+length > len(b) {
		return 0, 0, false
	}
	value := uint64(b[at])
	if !keepMarker {
		value &= uint64(0xff >> length)
	}
	for _, c := range b[at+1 : at+length] {
		value = value<<8 | uint64(c)
	}
	return value, length, true
}

func readElement(b []byte, at, limit int) (ebmlElement, bool) {
	id, idLength, ok := readVint(b, at, true)
	if !ok || idLength > 4 {
		return ebmlElement{}, false
	}
	size, sizeLength, ok := readVint(b[:limit], at+idLength, false)
	if !ok {
		return ebmlElement{}, false
	}
	e := ebmlElement{id: id, start: at, data: at + idLength + sizeLength}
	if size == uint64(1)<<(7*sizeLength)-1 {
		e.unknownSize, e.end = true, limit
		return e, true
	}
	if size > uint64(limit-e.data) {
		return ebmlElement{}, false
	}
	e.end = e.data + int(size)
	return e, true
}

// children lists the elements that exactly fill b[from:to].
func children(b []byte, from, to int) ([]ebmlElement, bool) {
	var out []ebmlElement
	for at := from; at < to; {
		e, ok := readElement(b, at, to)
		if !ok || e.unknownSize {
			return nil, false
		}
		out = append(out, e)
		at = e.end
	}
	return out, true
}

// voidElement overwrites b[start:end] with one zero-filled Void element.
func voidElement(b []byte, start, end int) {
	length := end - start
	clear(b[start:end])
	b[start] = ebmlVoid
	n := length - 1
	value := uint64(0)
	if length >= 9 {
		n, value = 8, uint64(length-9)
	}
	encoded := value | uint64(1)<<(7*n)
	for i := n - 1; i >= 0; i-- {
		b[start+1+i] = byte(encoded)
		encoded >>= 8
	}
}

func readUint(b []byte) (uint64, bool) {
	if len(b) > 8 {
		return 0, false
	}
	var value uint64
	for _, c := range b {
		value = value<<8 | uint64(c)
	}
	return value, true
}

func cleanWebM(b []byte) (int, int, error) {
	header, ok := readElement(b, 0, len(b))
	if !ok || header.id != ebmlHeader || header.unknownSize {
		return 0, 0, errClipFormat
	}
	fields, ok := children(b, header.data, header.end)
	if !ok {
		return 0, 0, errClipFormat
	}
	webm := false
	for _, f := range fields {
		if f.id == ebmlDocType {
			webm = strings.TrimRight(string(b[f.data:f.end]), "\x00") == "webm"
		}
	}
	if !webm {
		return 0, 0, errClipFormat
	}
	segment, ok := readElement(b, header.end, len(b))
	if !ok || segment.id != webmSegment {
		return 0, 0, errClipFormat
	}
	// Only Void padding may follow a sized Segment.
	for at := segment.end; at < len(b); {
		e, ok := readElement(b, at, len(b))
		if !ok || e.id != ebmlVoid || e.unknownSize {
			return 0, 0, errClipFormat
		}
		at = e.end
	}
	width, height, videos := 0, 0, 0
	var seekHeads []ebmlElement
	for at := segment.data; at < segment.end; {
		e, ok := readElement(b, at, segment.end)
		if !ok || !webmSegmentChildren[e.id] {
			return 0, 0, errClipFormat
		}
		if e.unknownSize {
			// Recorders such as browsers write clusters without a size; such
			// a cluster ends where the next Segment-level element begins.
			if e.id != webmCluster {
				return 0, 0, errClipFormat
			}
			end := e.data
			for end < segment.end {
				id, _, ok := readVint(b, end, true)
				if ok && webmBoundaries[id] {
					break
				}
				child, ok := readElement(b, end, segment.end)
				if !ok || child.unknownSize {
					return 0, 0, errClipFormat
				}
				end = child.end
			}
			e.end = end
		}
		switch e.id {
		case webmInfo:
			fields, ok := children(b, e.data, e.end)
			if !ok {
				return 0, 0, errClipFormat
			}
			for _, f := range fields {
				if f.id == webmTitle || f.id == webmDateUTC || f.id == webmMuxingApp || f.id == webmWritingApp {
					voidElement(b, f.start, f.end)
				}
			}
		case webmTracks:
			entries, ok := children(b, e.data, e.end)
			if !ok {
				return 0, 0, errClipFormat
			}
			for _, entry := range entries {
				if entry.id != webmTrackEntry {
					continue
				}
				w, h, video, err := webmTrack(b, entry)
				if err != nil {
					return 0, 0, err
				}
				if video {
					videos++
					if width == 0 {
						width, height = w, h
					}
				}
			}
		case webmSeekHead:
			seekHeads = append(seekHeads, e)
		default:
			if webmRemoved[e.id] {
				voidElement(b, e.start, e.end)
			}
		}
		at = e.end
	}
	if videos == 0 {
		return 0, 0, errClipNoVideo
	}
	// Seek entries that pointed at removed elements are removed too.
	for _, head := range seekHeads {
		seeks, ok := children(b, head.data, head.end)
		if !ok {
			return 0, 0, errClipFormat
		}
		for _, seek := range seeks {
			if seek.id != webmSeek {
				continue
			}
			fields, ok := children(b, seek.data, seek.end)
			if !ok {
				return 0, 0, errClipFormat
			}
			for _, f := range fields {
				if id, _, ok := readVint(b[:f.end], f.data, true); f.id == webmSeekID && ok && webmRemoved[id] {
					voidElement(b, seek.start, seek.end)
				}
			}
		}
	}
	return width, height, nil
}

var webmCodecs = map[string]int{"V_VP8": 1, "V_VP9": 1, "V_AV1": 1, "A_OPUS": 2, "A_VORBIS": 2}

func webmTrack(b []byte, entry ebmlElement) (int, int, bool, error) {
	fields, ok := children(b, entry.data, entry.end)
	if !ok {
		return 0, 0, false, errClipFormat
	}
	var kind uint64
	var codec string
	width, height := 0, 0
	for _, f := range fields {
		switch f.id {
		case webmTrackType:
			if kind, ok = readUint(b[f.data:f.end]); !ok {
				return 0, 0, false, errClipFormat
			}
		case webmCodecID:
			codec = strings.TrimRight(string(b[f.data:f.end]), "\x00")
		case webmTrackName:
			voidElement(b, f.start, f.end)
		case webmVideo:
			video, ok := children(b, f.data, f.end)
			if !ok {
				return 0, 0, false, errClipFormat
			}
			for _, v := range video {
				value, ok := readUint(b[v.data:v.end])
				if ok && value <= 16384 && v.id == webmPixelWidth {
					width = int(value)
				} else if ok && value <= 16384 && v.id == webmPixelHeight {
					height = int(value)
				}
			}
		}
	}
	if kind != 1 && kind != 2 {
		return 0, 0, false, errClipTrack
	}
	if webmCodecs[codec] != int(kind) {
		return 0, 0, false, errClipCodec
	}
	return width, height, kind == 1, nil
}

// --- MP4 ---

type mp4Box struct {
	kind             string
	start, data, end int
}

// boxes lists the boxes that exactly fill b[from:to]. A size of zero means
// "to the end", which only the last top-level box may use.
func boxes(b []byte, from, to int, topLevel bool) ([]mp4Box, bool) {
	var out []mp4Box
	for at := from; at < to; {
		if to-at < 8 {
			return nil, false
		}
		size := uint64(binary.BigEndian.Uint32(b[at:]))
		box := mp4Box{kind: string(b[at+4 : at+8]), start: at, data: at + 8}
		switch size {
		case 0:
			if !topLevel {
				return nil, false
			}
			size = uint64(to - at)
		case 1:
			if to-at < 16 {
				return nil, false
			}
			size, box.data = binary.BigEndian.Uint64(b[at+8:]), at+16
		}
		if size < uint64(box.data-at) || size > uint64(to-at) {
			return nil, false
		}
		box.end = at + int(size)
		out = append(out, box)
		at = box.end
	}
	return out, true
}

// freeBox turns a box into a zero-filled free box of the same size.
func freeBox(b []byte, box mp4Box) {
	copy(b[box.start+4:box.start+8], "free")
	clear(b[box.data:box.end])
}

var mp4Brands = map[string]bool{"isom": true, "iso2": true, "iso3": true, "iso4": true, "iso5": true, "iso6": true, "mp41": true, "mp42": true, "avc1": true, "M4V ": true, "dash": true, "av01": true, "msnv": true}

var mp4Codecs = map[string]string{"avc1": "vide", "avc3": "vide", "hvc1": "vide", "hev1": "vide", "av01": "vide", "vp09": "vide", "mp4a": "soun", "Opus": "soun"}

// zeroTimes clears the creation and modification times at the start of a
// full box: mvhd, tkhd and mdhd share this layout.
func zeroTimes(b []byte, box mp4Box) (int, bool) {
	if box.end-box.data < 4 {
		return 0, false
	}
	width := 4
	if b[box.data] == 1 {
		width = 8
	}
	if box.end-box.data < 4+2*width {
		return 0, false
	}
	clear(b[box.data+4 : box.data+4+2*width])
	return width, true
}

func cleanMP4(b []byte) (int, int, error) {
	top, ok := boxes(b, 0, len(b), true)
	if !ok || len(top) == 0 || top[0].kind != "ftyp" {
		return 0, 0, errClipFormat
	}
	ftyp := top[0]
	if ftyp.end-ftyp.data < 8 || (ftyp.end-ftyp.data)%4 != 0 {
		return 0, 0, errClipFormat
	}
	brand := string(b[ftyp.data : ftyp.data+4])
	if brand == "qt  " {
		return 0, 0, errClipFormat
	}
	known := mp4Brands[brand]
	for at := ftyp.data + 8; at < ftyp.end; at += 4 {
		known = known || mp4Brands[string(b[at:at+4])]
	}
	if !known {
		return 0, 0, errClipFormat
	}
	moovs, mdats := 0, 0
	width, height, videos := 0, 0, 0
	for _, box := range top[1:] {
		switch box.kind {
		case "moov":
			moovs++
			w, h, v, err := cleanMoov(b, box)
			if err != nil {
				return 0, 0, err
			}
			width, height, videos = w, h, v
		case "mdat":
			if box.end > box.data {
				mdats++
			}
		case "free", "skip", "wide", "moof", "mfra", "sidx", "styp":
		case "ftyp":
			return 0, 0, errClipFormat
		default:
			// meta, uuid (XMP) and anything unknown, such as vendor
			// trailers, may hold metadata.
			freeBox(b, box)
		}
	}
	if moovs != 1 || mdats == 0 {
		return 0, 0, errClipFormat
	}
	if videos == 0 {
		return 0, 0, errClipNoVideo
	}
	return width, height, nil
}

func cleanMoov(b []byte, moov mp4Box) (int, int, int, error) {
	inside, ok := boxes(b, moov.data, moov.end, false)
	if !ok {
		return 0, 0, 0, errClipFormat
	}
	width, height, videos := 0, 0, 0
	headers := 0
	for _, box := range inside {
		switch box.kind {
		case "mvhd":
			headers++
			if _, ok := zeroTimes(b, box); !ok {
				return 0, 0, 0, errClipFormat
			}
		case "trak":
			w, h, video, err := cleanTrak(b, box)
			if err != nil {
				return 0, 0, 0, err
			}
			if video {
				videos++
				if width == 0 {
					width, height = w, h
				}
			}
		case "mvex", "iods", "free", "skip":
		default:
			freeBox(b, box) // udta, meta, uuid and unknown boxes
		}
	}
	if headers != 1 {
		return 0, 0, 0, errClipFormat
	}
	return width, height, videos, nil
}

func cleanTrak(b []byte, trak mp4Box) (int, int, bool, error) {
	inside, ok := boxes(b, trak.data, trak.end, false)
	if !ok {
		return 0, 0, false, errClipFormat
	}
	width, height := 0, 0
	handler, codec := "", ""
	for _, box := range inside {
		switch box.kind {
		case "tkhd":
			times, ok := zeroTimes(b, box)
			// width and height are 16.16 fixed point at the end of tkhd.
			// After version and flags: two times, track ID, reserved, a
			// duration as wide as the times, then 52 bytes of layout.
			offset := box.data + 4 + 3*times + 8 + 52
			if !ok || box.end-offset < 8 {
				return 0, 0, false, errClipFormat
			}
			w, h := binary.BigEndian.Uint32(b[offset:])>>16, binary.BigEndian.Uint32(b[offset+4:])>>16
			if w <= 16384 && h <= 16384 {
				width, height = int(w), int(h)
			}
		case "mdia":
			var err error
			if handler, codec, err = cleanMdia(b, box); err != nil {
				return 0, 0, false, err
			}
		case "edts", "tref", "tapt", "free", "skip":
		default:
			freeBox(b, box)
		}
	}
	if handler != "vide" && handler != "soun" {
		return 0, 0, false, errClipTrack
	}
	if mp4Codecs[codec] != handler {
		return 0, 0, false, errClipCodec
	}
	return width, height, handler == "vide", nil
}

func cleanMdia(b []byte, mdia mp4Box) (string, string, error) {
	inside, ok := boxes(b, mdia.data, mdia.end, false)
	if !ok {
		return "", "", errClipFormat
	}
	handler, codec := "", ""
	for _, box := range inside {
		switch box.kind {
		case "mdhd":
			if _, ok := zeroTimes(b, box); !ok {
				return "", "", errClipFormat
			}
		case "hdlr":
			// version and flags, pre_defined, then the handler type.
			if box.end-box.data < 12 {
				return "", "", errClipFormat
			}
			handler = string(b[box.data+8 : box.data+12])
			// The rest is a name such as "Core Media Video"; clear it.
			if box.end-box.data > 24 {
				clear(b[box.data+24 : box.end])
			}
		case "minf":
			minf, ok := boxes(b, box.data, box.end, false)
			if !ok {
				return "", "", errClipFormat
			}
			for _, part := range minf {
				if part.kind != "stbl" {
					continue
				}
				stbl, ok := boxes(b, part.data, part.end, false)
				if !ok {
					return "", "", errClipFormat
				}
				for _, table := range stbl {
					if table.kind != "stsd" {
						continue
					}
					// version and flags, entry count, then sample entries.
					entries, ok := boxes(b, min(table.data+8, table.end), table.end, false)
					if table.end-table.data < 8 || !ok || len(entries) == 0 {
						return "", "", errClipFormat
					}
					codec = entries[0].kind
					for _, entry := range entries {
						// A visual sample entry names the encoder in a
						// 32-byte field 42 bytes in; blank it.
						if mp4Codecs[entry.kind] == "vide" && entry.end-entry.data >= 74 {
							clear(b[entry.data+42 : entry.data+74])
						}
					}
				}
			}
		}
	}
	return handler, codec, nil
}

// clipSizes checks a post's clips against the per-post limits.
func clipSizes(clips []Clip) error {
	if len(clips) > MaxClips {
		return fmt.Errorf("choose up to %d clips", MaxClips)
	}
	var total int64
	for _, c := range clips {
		if c.Size < 1 || c.Size > MaxClipBytes || int64(len(c.Data)) != c.Size || c.Kind != "webm" && c.Kind != "mp4" {
			return ErrInvalid
		}
		total += c.Size
	}
	if total > MaxPostClipBytes {
		return fmt.Errorf("a post's clips can add up to %s", ui.Size(MaxPostClipBytes))
	}
	return nil
}

// clipChunks splits a clip for storage, so serving a range reads only the
// chunks it needs.
func clipChunks(data []byte) [][]byte {
	chunks := make([][]byte, 0, int(math.Ceil(float64(len(data))/clipChunkBytes)))
	for len(data) > 0 {
		n := min(len(data), clipChunkBytes)
		chunks = append(chunks, data[:n])
		data = data[n:]
	}
	return chunks
}
