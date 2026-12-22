package embeddings

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/base64"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// extractLimit is how much extracted text one file carries into its vector:
// enough for the meaning of a document, bounded so one long file cannot eat
// the endpoint's context or the queue's time.
const extractLimit = 12000

// ExtractText reads the searchable text out of a file. PDFs are unpacked
// stream by stream and their text operators read; DOCX is its document part;
// plain text, markup and source files are taken as they are. Images are not
// handled here — the caller embeds those as pictures, not as text. A file
// nothing could be read out of answers empty, and the caller falls back to
// its name and type, which are worth searching by on their own.
func ExtractText(name, mime string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(name))
	mime = strings.ToLower(strings.TrimSpace(mime))
	switch {
	case mime == "application/pdf" || ext == ".pdf":
		return limit(pdfText(data))
	case ext == ".docx":
		return limit(docxText(data))
	case mime == "text/html" || mime == "application/xhtml+xml" || ext == ".html" || ext == ".htm" || ext == ".xhtml":
		return limit(StripHTML(string(data)))
	case ext == ".svg" || mime == "image/svg+xml":
		// An SVG is XML: its text is searchable, and its structure is noise.
		return limit(StripHTML(string(data)))
	case ext == ".rtf":
		return limit(rtfText(data))
	case isTextMime(mime) || isTextExt(ext):
		return limit(strings.ToValidUTF8(string(data), ""))
	default:
		return ""
	}
}

func isTextMime(mime string) bool {
	return strings.HasPrefix(mime, "text/") ||
		mime == "application/json" || mime == "application/xml" ||
		mime == "application/javascript" || mime == "application/x-sh"
}

var textExts = map[string]bool{
	".txt": true, ".md": true, ".markdown": true, ".csv": true, ".tsv": true,
	".json": true, ".jsonl": true, ".xml": true, ".log": true, ".yaml": true,
	".yml": true, ".toml": true, ".ini": true, ".cfg": true, ".conf": true,
	".properties": true, ".sql": true, ".sh": true, ".bash": true, ".py": true,
	".js": true, ".mjs": true, ".ts": true, ".tsx": true, ".jsx": true,
	".go": true, ".rs": true, ".c": true, ".h": true, ".cpp": true,
	".hpp": true, ".java": true, ".rb": true, ".php": true, ".css": true,
	".scss": true, ".kt": true, ".swift": true, ".lua": true, ".pl": true,
}

func isTextExt(ext string) bool { return textExts[ext] }

// --- PDF ------------------------------------------------------------------------

// pdfText walks the file's stream objects, inflates the ones that are
// compressed, and reads the text-drawing operators out of the content. It is
// a best-effort reader: a generated PDF comes out whole, a scanned one comes
// out empty — and the empty case falls back to the file's name, which is why
// "invoice-2026.pdf" is still findable by "invoice" even when its pages are
// pictures.
func pdfText(data []byte) string {
	var b strings.Builder
	pos := 0
	// The bound is in bytes, generous over the rune limit: UTF-8 carries at
	// most four bytes a rune, so this stops the walk well past any useful
	// extraction without counting runes on every pass.
	for pos < len(data) && b.Len() < 8*extractLimit {
		i := bytes.Index(data[pos:], []byte("stream"))
		if i < 0 {
			break
		}
		i += pos
		// "endstream" contains "stream": a match inside it is not a stream's
		// beginning.
		if i >= 3 && bytes.Equal(data[i-3:i], []byte("end")) {
			pos = i + len("stream")
			continue
		}
		start := i + len("stream")
		for start < len(data) && (data[start] == '\r' || data[start] == '\n') {
			start++
		}
		endRel := bytes.Index(data[start:], []byte("endstream"))
		if endRel < 0 {
			break
		}
		chunk := data[start : start+endRel]
		pos = start + endRel
		if t := decodePDFStream(chunk); t != "" {
			b.WriteString(t)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func decodePDFStream(chunk []byte) string {
	// Content streams are almost always flate-compressed; the rare plain one
	// is read as it stands when it carries text operators.
	r := flate.NewReader(bytes.NewReader(chunk))
	out, readErr := io.ReadAll(io.LimitReader(r, 4<<20))
	_ = r.Close()
	if readErr == nil && len(out) > 0 {
		return pdfContentText(out)
	}
	if bytes.Contains(chunk, []byte("Tj")) || bytes.Contains(chunk, []byte("TJ")) {
		return pdfContentText(chunk)
	}
	return ""
}

var (
	pdfTJArray = regexp.MustCompile(`\[(.*?)\]\s*TJ`)
	pdfSingle  = regexp.MustCompile(`\(((?:\\.|[^\\()])*)\)\s*(?:Tj|'|")`)
	pdfString  = regexp.MustCompile(`\(((?:\\.|[^\\()])*)\)`)
)

// pdfContentText reads the strings a content stream draws: the members of TJ
// arrays and the operands of the single-show operators. Text is assembled in
// the order it is drawn, which is reading order for anything laid out
// normally.
func pdfContentText(content []byte) string {
	var b strings.Builder
	for _, m := range pdfTJArray.FindAllSubmatch(content, -1) {
		for _, sm := range pdfString.FindAllSubmatch(m[1], -1) {
			b.WriteString(pdfUnescape(sm[1]))
			b.WriteByte(' ')
		}
		b.WriteByte('\n')
	}
	for _, m := range pdfSingle.FindAllSubmatch(content, -1) {
		b.WriteString(pdfUnescape(m[1]))
		b.WriteByte('\n')
	}
	return b.String()
}

// pdfUnescape resolves the escapes inside a PDF literal string: the control
// escapes, the octal ones, and the line continuation.
func pdfUnescape(s []byte) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i == len(s)-1 {
			b.WriteByte(c)
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'b':
			b.WriteByte(8)
		case 'f':
			b.WriteByte(12)
		case '(', ')', '\\':
			b.WriteByte(s[i])
		case '\n':
			// A backslash at the end of a line is a continuation, not a
			// character: both vanish.
		default:
			if s[i] >= '0' && s[i] <= '7' {
				val := int(s[i] - '0')
				for j := 0; j < 2 && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '7'; j++ {
					i++
					val = val*8 + int(s[i]-'0')
				}
				if val > 0 && val < 128 {
					b.WriteByte(byte(val))
				}
			} else {
				b.WriteByte(s[i])
			}
		}
	}
	return b.String()
}

// --- DOCX -----------------------------------------------------------------------

func docxText(data []byte) string {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return ""
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return ""
		}
		raw, err := io.ReadAll(io.LimitReader(rc, 8<<20))
		_ = rc.Close()
		if err != nil {
			return ""
		}
		xml := string(raw)
		// Paragraph ends become line breaks before the tags go, so the text
		// keeps its shape instead of running into one line.
		xml = regexp.MustCompile(`</w:p>`).ReplaceAllString(xml, "\n")
		xml = regexp.MustCompile(`<w:tab[^>]*/>`).ReplaceAllString(xml, " ")
		xml = stripAllTags.ReplaceAllString(xml, "")
		return strings.TrimSpace(unescapeXML(xml))
	}
	return ""
}

// --- RTF ------------------------------------------------------------------------

// rtfText strips the control words and groups the format is made of and keeps
// the words: an approximation, but a RTF's words are its text.
func rtfText(data []byte) string {
	s := string(data)
	s = regexp.MustCompile(`\{\\\*?[^{}]*\}`).ReplaceAllString(s, "")
	s = regexp.MustCompile(`\\'([0-9a-fA-F]{2})`).ReplaceAllStringFunc(s, func(m string) string {
		v, err := strconv.ParseUint(m[2:], 16, 8)
		if err != nil {
			return ""
		}
		return string(rune(v))
	})
	s = regexp.MustCompile(`\\[a-zA-Z]+-?\d* ?`).ReplaceAllString(s, "")
	s = regexp.MustCompile(`\\['\\{}"]`).ReplaceAllString(s, "")
	s = strings.NewReplacer("{", "", "}", "").Replace(s)
	return strings.TrimSpace(s)
}

// --- HTML -----------------------------------------------------------------------

var (
	// The words inside script and style are not the page's text: they are the
	// machinery, and an index of them would match everything and nothing.
	// RE2 has no backreferences, so each tag gets its own pattern.
	stripScript  = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>`)
	stripStyle   = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style\s*>`)
	stripAllTags = regexp.MustCompile(`<[^>]*>`)
	spaceRun     = regexp.MustCompile(`[ \t\r\f\v]{2,}`)
	numEntityRE  = regexp.MustCompile(`&#(\d+);`)
	hexEntityRE  = regexp.MustCompile(`&#[xX]([0-9a-fA-F]+);`)
)

// StripHTML reduces markup to the words it carries: tags out, entities
// resolved, runs of whitespace collapsed. It is for embedding and preview, not
// for rendering — nothing here is safe to put in a page.
func StripHTML(html string) string {
	// The words inside script and style are not the page's text: they are the
	// machinery, and an index of them would match everything and nothing.
	s := stripScript.ReplaceAllString(html, " ")
	s = stripStyle.ReplaceAllString(s, " ")
	s = stripAllTags.ReplaceAllString(s, " ")
	s = unescapeXML(s)
	s = spaceRun.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// unescapeXML resolves the named and numeric character references markup
// carries: the entities are the text, and an index of "&amp;" would miss the
// message it stands for.
func unescapeXML(s string) string {
	s = numEntityRE.ReplaceAllStringFunc(s, func(m string) string {
		return entityRune(m, 10)
	})
	s = hexEntityRE.ReplaceAllStringFunc(s, func(m string) string {
		return entityRune(m, 16)
	})
	return strings.NewReplacer(
		"&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'",
		"&nbsp;", " ",
	).Replace(s)
}

func entityRune(m string, base int) string {
	digits := strings.TrimRight(strings.TrimLeft(m, "&#xX"), ";")
	v, err := strconv.ParseUint(digits, base, 32)
	if err != nil || v == 0 || v > 0x10FFFF {
		return ""
	}
	return string(rune(v))
}

// --- images ---------------------------------------------------------------------

// isRasterImage reports whether the file is a picture the endpoint embeds as
// an image. SVG is markup, not a raster: it is read as text instead.
func isRasterImage(mime, name string) bool {
	if strings.HasPrefix(mime, "image/") && mime != "image/svg+xml" {
		return true
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff",
		".avif", ".heic", ".heif":
		return true
	}
	return false
}

// dataURL renders the image bytes as the data: URL the multimodal embeddings
// request carries.
func dataURL(mime string, data []byte) string {
	if !strings.Contains(mime, "/") {
		mime = "image/png"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// limit bounds the extracted text at the rune count one file may carry.
func limit(s string) string {
	r := []rune(s)
	if len(r) <= extractLimit {
		return s
	}
	return string(r[:extractLimit])
}
