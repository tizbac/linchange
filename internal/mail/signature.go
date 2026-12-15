package mail

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Signature composition: the HTML a user keeps as their signature, and the two
// things that have to happen to it before it can go into a message.
//
// The first is the plain text. A message is multipart/alternative and both parts
// are read by somebody, so the signature has to appear in each of them. Deriving
// the text from the HTML here rather than storing a second copy means the two
// parts cannot disagree, which is the failure nobody notices until a recipient
// reads the plain-text version and finds a logo's worth of nothing.
//
// The second is the images. A signature is written with a logo in it, and the
// browser the user composed it in will have produced a data: URI for that logo.
// A data: URI is the wrong thing to send, though: Outlook refuses to render it,
// several webmail clients strip it outright, and it makes the message several
// times larger than the image. The way mail actually carries an image is as a
// MIME part with a Content-ID that the body refers to as cid:. So every data:
// URI in the signature is decoded into an inline part and the reference is
// rewritten to point at it.

// MaxSignatureBytes bounds a signature.
//
// It is the same number as the user_signatures_html_size constraint, and it is
// stated in both places because the column lives in SQL and this lives in Go and
// neither can call the other. A signature this size is far beyond a logo, and
// below what a pasted screenshot reaches.
const MaxSignatureBytes = 262144

// InlineImage is an image lifted out of an HTML body and turned into a MIME
// part.
type InlineImage struct {
	// ContentID is the part's Content-ID, without angle brackets, which is what
	// a cid: reference in the body carries.
	ContentID string
	Filename  string
	// ContentType is the media type of the decoded bytes.
	ContentType string
	Data        []byte
}

// inlineImageTypes are the image media types that may be inlined, with the
// extension each is given as a part filename.
//
// The list is explicit because the default answer to "is this a thing to put in
// an email body" has to be no. SVG is excluded, and that exclusion is most of the
// reason for the list: an SVG is a document that can carry script, and several
// clients will render one straight out of a message. Everything here is a raster
// format that a client either draws or ignores, with no code of its own.
var inlineImageTypes = map[string]string{
	"image/png":      ".png",
	"image/jpeg":     ".jpg",
	"image/gif":      ".gif",
	"image/bmp":      ".bmp",
	"image/x-ms-bmp": ".bmp",
	"image/webp":     ".webp",
}

// PrepareSignature returns the HTML body with its images turned into MIME parts.
//
// The returned HTML has had its data: URIs replaced by cid: references, and the
// images are returned for the caller to attach inline. A data: URI that is not a
// permitted image is left exactly as it is: rewriting it is not possible without
// the bytes, and dropping the image would be worse than leaving a reference the
// recipient's client may or may not honour.
//
// The domain is used for the Content-IDs, which are minted rather than supplied
// so that two images in one signature cannot collide.
func PrepareSignature(body, domain string) (string, []InlineImage, error) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return "", nil, nil
	}

	// Checked here as well as by the column constraint, so that a signature
	// assembled from parts which each fit can still be refused before it is
	// spent on a message.
	if len(trimmed) > MaxSignatureBytes {
		return "", nil, fmt.Errorf("mail: the signature is %d bytes, over the %d limit",
			len(trimmed), MaxSignatureBytes)
	}

	nodes, err := parseFragment(trimmed)
	if err != nil {
		return "", nil, fmt.Errorf("mail: read the signature: %w", err)
	}

	var images []InlineImage
	for _, n := range nodes {
		if err := collectInlineImages(n, domain, &images); err != nil {
			return "", nil, err
		}
	}

	var buf bytes.Buffer
	for _, n := range nodes {
		if err := html.Render(&buf, n); err != nil {
			return "", nil, fmt.Errorf("mail: write the signature: %w", err)
		}
	}
	return buf.String(), images, nil
}

// CleanEditableHTML applies the editable-body markup policy without changing
// storage or MIME structure. It is idempotent: cleaning an already-clean value
// produces the same bytes, and image data URIs stay as editable data URIs so
// saving and reopening a draft or signature does not rewrite them to cid:
// references or mint new identifiers. PrepareSignature performs the MIME
// conversion only when sending.
func CleanEditableHTML(body string) (string, error) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return "", nil
	}
	nodes, err := parseFragment(trimmed)
	if err != nil {
		return "", fmt.Errorf("mail: read editable HTML: %w", err)
	}
	var buf bytes.Buffer
	for _, n := range nodes {
		if err := html.Render(&buf, n); err != nil {
			return "", fmt.Errorf("mail: write editable HTML: %w", err)
		}
	}
	return buf.String(), nil
}

// collectInlineImages walks the tree and turns every permitted data: URI into an
// image part, rewriting the reference to point at it.
func collectInlineImages(n *html.Node, domain string, images *[]InlineImage) error {
	if n.Type == html.ElementNode && n.DataAtom == atom.Img {
		contentType, data, ok := decodeImageURI(attr(n, "src"))
		if ok {
			id, err := newContentID(domain)
			if err != nil {
				return err
			}
			*images = append(*images, InlineImage{
				ContentID:   id,
				Filename:    id + inlineImageTypes[contentType],
				ContentType: contentType,
				Data:        data,
			})
			// Without angle brackets, because cid: carries a bare Content-ID
			// rather than an addr-spec and clients that accept one form reject
			// the other.
			setAttr(n, "src", "cid:"+id)
		}
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if err := collectInlineImages(child, domain, images); err != nil {
			return err
		}
	}
	return nil
}

// decodeImageURI reads a data: URI holding a permitted image.
//
// The boolean is false for anything else: not a data: URI, not base64, not an
// image type that may be inlined, or not decodable. Each of those means the
// caller leaves the reference alone, which is the safe outcome.
func decodeImageURI(src string) (contentType string, data []byte, ok bool) {
	if !strings.HasPrefix(src, "data:") {
		return "", nil, false
	}
	rest := src[len("data:"):]

	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return "", nil, false
	}
	meta, payload := rest[:comma], rest[comma+1:]

	// RFC 2397 makes base64 optional, but a signature's images arrive as base64
	// from every browser that can produce one, and a URL-encoded payload here
	// would be text that was never meant to be an image.
	fields := strings.Split(meta, ";")
	if len(fields) < 2 || !strings.EqualFold(strings.TrimSpace(fields[len(fields)-1]), "base64") {
		return "", nil, false
	}

	mediaType := strings.ToLower(strings.TrimSpace(fields[0]))
	extension, permitted := inlineImageTypes[mediaType]
	if !permitted {
		return "", nil, false
	}

	payload = strings.TrimSpace(payload)
	// Standard first, then raw, because some producers emit base64 without the
	// padding and rescuing a logo that would otherwise arrive as a broken
	// reference costs one wasted attempt.
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		if data, err = base64.RawStdEncoding.DecodeString(payload); err != nil {
			return "", nil, false
		}
	}
	if len(data) == 0 {
		return "", nil, false
	}
	_ = extension
	return mediaType, data, true
}

// newContentID mints an identifier for an inline part.
//
// It uses the same construction as a Message-ID: random bytes in front so two
// images cannot share one, and a hostname at the end so the value is a plausible
// globally unique string rather than a bare counter. The domain is the sending
// host, so a client that is suspicious of an inline part has one that at least
// appears to have come from the sender.
func newContentID(domain string) (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		// The same reasoning as NewMessageID: the uniqueness that matters is the
		// random component, and a failing system RNG is not a reason to send a
		// message whose logo cannot be resolved. The counter keeps two calls in
		// the same failing process apart.
		binary.BigEndian.PutUint64(random[:8], uint64(time.Now().UnixNano()))
		binary.BigEndian.PutUint64(random[8:], idCounter.Add(1))
	}
	d := strings.TrimPrefix(strings.ToLower(domain), "@")
	if d == "" || strings.ContainsAny(d, " \t<>@") {
		d = "localhost"
	}
	return hex.EncodeToString(random[:]) + "@" + d, nil
}

// SignatureText renders a signature as the plain-text alternative.
//
// It is the HTML converted rather than a second stored copy, so a change to the
// HTML is a change to both parts at once. An empty signature comes back empty,
// which is what lets a caller append unconditionally.
func SignatureText(sigHTML string) string {
	if strings.TrimSpace(sigHTML) == "" {
		return ""
	}
	nodes, err := parseFragment(sigHTML)
	if err != nil {
		// The HTML was accepted once, when it was stored, so a parse failure
		// here means something rewrote it since. Sending a message with a
		// signature that is literal markup is the worst of the three outcomes,
		// so it is the one returned.
		return strings.TrimSpace(sigHTML)
	}
	var sb strings.Builder
	for _, n := range nodes {
		writeText(&sb, n)
	}
	return strings.TrimSpace(collapseBlankLines(sb.String()))
}

// writeText walks the tree and writes the plain text of what it finds.
func writeText(sb *strings.Builder, n *html.Node) {
	switch {
	case n.Type == html.TextNode:
		sb.WriteString(n.Data)
		return
	case n.Type != html.ElementNode:
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			writeText(sb, child)
		}
		return
	}

	// An image has no text equivalent, and an empty gap where a logo was reads
	// as a mistake. One with alternative text says what it was; one without says
	// nothing, which is the same as what the reader would have got anyway.
	if n.DataAtom == atom.Img {
		if alt := strings.TrimSpace(attr(n, "alt")); alt != "" {
			sb.WriteString("[" + alt + "]")
		}
		return
	}

	// Every block ends a line and <br> is one. Both are emitted for a block,
	// because a <p> ending in a <br> has two line endings to lose and only one
	// of them is the break the user typed; collapseBlankLines folds the result.
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		writeText(sb, child)
	}
	if n.DataAtom == atom.Br || blockElements[n.DataAtom] {
		sb.WriteString("\n\n")
	}
}

// blockElements are the elements that end a line in plain text.
var blockElements = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Li: true, atom.H1: true, atom.H2: true,
	atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Blockquote: true, atom.Pre: true, atom.Ul: true, atom.Ol: true,
	atom.Hr: true, atom.Table: true,
}

// collapseBlankLines folds the runs of newlines the walker emits into single
// blank lines, so a signature does not arrive padded with space that came from
// the markup rather than from the user.
func collapseBlankLines(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	pending := 0
	for _, r := range s {
		if r == '\n' {
			pending++
			continue
		}
		if pending > 0 {
			out.WriteString("\n\n")
			pending = 0
		}
		out.WriteRune(r)
	}
	if pending > 0 {
		out.WriteString("\n\n")
	}
	return out.String()
}

// parseFragment reads an HTML fragment the way it appears inside a body, and
// returns its top-level nodes, with anything that can carry behaviour removed.
//
// ParseFragment rather than Parse, because Parse wraps its input in html, head
// and body, and rendering those back out would put a document skeleton into the
// middle of somebody's message.
//
// The sanitising is here rather than in either caller because a signature is
// pasted markup: it comes out of whatever the user copied from, and it is sent
// inside a message that somebody else chose to open. There is no way to review
// it between the two, so the element list below is what stands between a pasted
// signature and a recipient's mail client.
func parseFragment(s string) ([]*html.Node, error) {
	context := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	parsed, err := html.ParseFragment(strings.NewReader(s), context)
	if err != nil {
		return nil, err
	}
	// A node that was dropped is detached, and a detached node still renders, so
	// the ones that were removed, and the children that replaced an unwrapped
	// one, are gathered here rather than left for the renderer to trip over.
	var nodes []*html.Node
	for _, n := range parsed {
		nodes = append(nodes, sanitise(n)...)
	}
	return nodes, nil
}

// droppedElements are removed with their contents.
//
// Each is a thing that either runs, or brings in something that does. Their
// contents go with them because the contents are the code: keeping the text of a
// <script> would put "fetch('x')" in the plain-text part as though the user had
// written it, and keeping the children of an <object> is keeping the payload.
var droppedElements = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Iframe: true, atom.Object: true,
	atom.Embed: true, atom.Applet: true, atom.Svg: true, atom.Math: true,
	atom.Frame: true, atom.Frameset: true, atom.Template: true,
	atom.Canvas: true, atom.Video: true, atom.Audio: true, atom.Source: true,
	atom.Track: true, atom.Map: true, atom.Area: true, atom.Input: true,
	atom.Button: true, atom.Select: true, atom.Option: true,
	atom.Textarea: true, atom.Meta: true, atom.Link: true, atom.Base: true,
}

// unwrappedElements keep their contents but lose the element.
//
// These are containers whose purpose does not survive being sent, and a signature
// wrapped in one of them should still say what it says. A <form> around a name
// and an address is a layout habit from a word processor, and the address is
// worth keeping even though submitting it is not.
var unwrappedElements = map[atom.Atom]bool{
	atom.Label: true, atom.Fieldset: true, atom.Legend: true, atom.Noscript: true,
	atom.Center: true, atom.Font: true, atom.Big: true, atom.Form: true,
}

// allowedElements is the set of tags the editable-body policy keeps. It is
// aligned with the rich-text editor's toolbar: paragraphs, headings, basic
// inline formatting, lists, quotes/preformatted blocks, links and raster
// images. Anything else is unwrapped (or dropped if it carries behaviour).
var allowedElements = map[atom.Atom]bool{
	atom.P: true, atom.Br: true, atom.Div: true, atom.Span: true,
	atom.B: true, atom.Strong: true, atom.I: true, atom.Em: true,
	atom.U: true, atom.S: true, atom.Strike: true, atom.Del: true, atom.Ins: true,
	atom.Sub: true, atom.Sup: true, atom.Mark: true, atom.Small: true,
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true,
	atom.H5: true, atom.H6: true,
	atom.Blockquote: true, atom.Pre: true, atom.Code: true,
	atom.Ul: true, atom.Ol: true, atom.Li: true, atom.Hr: true,
	atom.Figure: true, atom.Figcaption: true,
	atom.A: true, atom.Img: true,
}

// allowedStyleProperties limits the CSS properties an inline style may carry.
// It covers what the formatting toolbar and a normal signature need while
// dropping positioning, generated content and anything that could fetch a URL.
var allowedStyleProperties = map[string]bool{
	"color":            true,
	"background-color": true,
	"font-family":      true,
	"font-size":        true,
	"font-style":       true,
	"font-weight":      true,
	"text-decoration":  true,
	"text-align":       true,
	"text-indent":      true,
	"line-height":      true,
	"letter-spacing":   true,
	"vertical-align":   true,
	"white-space":      true,
	"direction":        true,
	"list-style-type":  true,
	"margin":           true,
	"margin-top":       true,
	"margin-right":     true,
	"margin-bottom":    true,
	"margin-left":      true,
	"padding":          true,
	"padding-top":      true,
	"padding-right":    true,
	"padding-bottom":   true,
	"padding-left":     true,
	"border":           true,
	"border-top":       true,
	"border-right":     true,
	"border-bottom":    true,
	"border-left":      true,
	"border-color":     true,
	"border-style":     true,
	"border-width":     true,
	"border-radius":    true,
	"width":            true,
	"height":           true,
	"max-width":        true,
	"min-width":        true,
}

// approvedLinkSchemes are the only URL schemes allowed in an href. Links are
// navigations, so data: and blob: are absent as well as the script schemes.
var approvedLinkSchemes = []string{"http:", "https:", "mailto:"}

// styleValueUnsafe reports whether a CSS declaration value could load external
// content or execute. Property names are already allowlisted, and this is the
// second layer against values such as url(...), expression(...) or CSS escapes.
func styleValueUnsafe(value string) bool {
	flat := flattenURL(value)
	for _, bad := range []string{
		"url(", "expression(", "javascript:", "vbscript:", "@import",
		"behavior:", "-moz-binding", "/*", "*/", "\\",
	} {
		if strings.Contains(flat, bad) {
			return true
		}
	}
	return false
}

// cleanStyle keeps only allowlisted property declarations with safe values.
func cleanStyle(style string) string {
	var kept []string
	for _, declaration := range strings.Split(style, ";") {
		decl := strings.TrimSpace(declaration)
		if decl == "" {
			continue
		}
		prop, value, ok := strings.Cut(decl, ":")
		if !ok {
			continue
		}
		prop = strings.ToLower(strings.TrimSpace(prop))
		value = strings.TrimSpace(value)
		if !allowedStyleProperties[prop] || value == "" || len(value) > 512 {
			continue
		}
		if styleValueUnsafe(value) {
			continue
		}
		kept = append(kept, prop+":"+value)
	}
	return strings.Join(kept, ";")
}

// validDimension accepts the simple image dimensions a pasted or resized
// image carries: a positive integer, optionally with a px or % suffix.
func validDimension(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" {
		return false
	}
	lower := strings.ToLower(v)
	for _, suffix := range []string{"px", "%"} {
		if strings.HasSuffix(lower, suffix) {
			v = v[:len(v)-len(suffix)]
			break
		}
	}
	if v == "" {
		return false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// validImageSrc validates an image source separately from a link. Raster
// data: images are what the editor produces when pasting; http(s), cid: and a
// single-slash relative path are also accepted. SVG and other executable
// documents are not raster images and are refused.
func validImageSrc(value string) bool {
	flat := flattenURL(value)
	if flat == "" {
		return false
	}
	if strings.HasPrefix(flat, "data:") {
		rest := flat[len("data:"):]
		meta, _, hasComma := strings.Cut(rest, ",")
		if !hasComma {
			return false
		}
		fields := strings.Split(meta, ";")
		if len(fields) < 2 || !strings.EqualFold(strings.TrimSpace(fields[len(fields)-1]), "base64") {
			return false
		}
		_, permitted := inlineImageTypes[strings.ToLower(strings.TrimSpace(fields[0]))]
		return permitted
	}
	if strings.HasPrefix(flat, "cid:") || strings.HasPrefix(flat, "http:") || strings.HasPrefix(flat, "https:") {
		return true
	}
	// A single-slash path is same-origin content; // is protocol-relative.
	return strings.HasPrefix(flat, "/") && !strings.HasPrefix(flat, "//")
}

// approvedLinkHref reports whether a link destination uses an approved scheme
// (or is a same-document #fragment).
func approvedLinkHref(value string) bool {
	flat := flattenURL(value)
	if flat == "" {
		return false
	}
	if strings.HasPrefix(flat, "#") {
		return true
	}
	for _, scheme := range approvedLinkSchemes {
		if strings.HasPrefix(flat, scheme) {
			return true
		}
	}
	return false
}

// sanitise removes behaviour from a parsed signature and returns the nodes that
// take the place of the one it was given: the node itself, its children if it
// was a container that only survives as text, or nothing at all if it was
// dropped.
func sanitise(n *html.Node) []*html.Node {
	if n.Type == html.CommentNode || n.Type == html.DoctypeNode {
		detach(n)
		return nil
	}
	if n.Type == html.ElementNode {
		if droppedElements[n.DataAtom] {
			// Taken out with its contents, because the contents are the code:
			// keeping the text of a <script> would put its source in the
			// plain-text part as though the user had written it.
			detach(n)
			return nil
		}
		if !allowedElements[n.DataAtom] || unwrappedElements[n.DataAtom] {
			// The children take this node's place, so what the user wrote
			// survives and the tag does not. They are put back before this node
			// rather than appended, because a form around a name is a layout
			// habit from a word processor and the name still has to come first.
			promoted := promoteChildren(n)
			if parent := n.Parent; parent != nil {
				for _, p := range promoted {
					parent.InsertBefore(p, n)
				}
			}
			detach(n)
			return promoted
		}
		sanitiseAttributes(n)
	}

	// The next sibling is read before the walk, because a child that was
	// detached has no NextSibling to step to afterwards.
	for child := n.FirstChild; child != nil; {
		next := child.NextSibling
		sanitise(child)
		child = next
	}
	return []*html.Node{n}
}

// promoteChildren detaches a node's children, sanitised and in order, and
// returns them.
func promoteChildren(n *html.Node) []*html.Node {
	var out []*html.Node
	for child := n.FirstChild; child != nil; {
		next := child.NextSibling
		detach(child)
		out = append(out, sanitise(child)...)
		child = next
	}
	n.FirstChild, n.LastChild = nil, nil
	return out
}

// sanitiseAttributes keeps only the attributes the editable-body policy
// allows for the element. Style declarations and URL attributes are validated
// by the helpers above, with image sources checked separately from links.
func sanitiseAttributes(n *html.Node) {
	kept := n.Attr[:0]
	var hasBlankTarget bool
	for _, a := range n.Attr {
		name := strings.ToLower(a.Key)
		if strings.HasPrefix(name, "on") {
			continue
		}
		allowed := false
		switch n.DataAtom {
		case atom.A:
			switch name {
			case "href":
				if approvedLinkHref(a.Val) {
					allowed = true
				}
			case "title":
				allowed = true
			case "target":
				if a.Val == "_blank" || a.Val == "_self" {
					allowed = true
					if a.Val == "_blank" {
						hasBlankTarget = true
					}
				}
			case "rel":
				if len(a.Val) <= 128 {
					allowed = true
				}
			}
		case atom.Img:
			switch name {
			case "src":
				if validImageSrc(a.Val) {
					allowed = true
				}
			case "alt", "title":
				allowed = true
			case "width", "height":
				if validDimension(a.Val) {
					allowed = true
				}
			}
		case atom.Ol:
			if name == "start" && validDimension(a.Val) {
				allowed = true
			}
		}
		switch name {
		case "style":
			if cleaned := cleanStyle(a.Val); cleaned != "" {
				a.Val = cleaned
				allowed = true
			}
		case "title":
			// title is already handled for links and images; other elements
			// may carry it as a harmless tooltip.
			if n.DataAtom != atom.A && n.DataAtom != atom.Img {
				allowed = true
			}
		case "align":
			switch n.DataAtom {
			case atom.P, atom.Div, atom.H1, atom.H2, atom.H3, atom.H4,
				atom.H5, atom.H6, atom.Blockquote:
				switch strings.ToLower(strings.TrimSpace(a.Val)) {
				case "left", "right", "center", "justify":
					allowed = true
				}
			}
		}
		if allowed {
			kept = append(kept, a)
		}
	}
	if hasBlankTarget {
		rel := ""
		for _, a := range kept {
			if strings.EqualFold(a.Key, "rel") {
				rel = strings.ToLower(a.Val)
				break
			}
		}
		if !strings.Contains(rel, "noopener") {
			// Put noopener in front of whatever the user had, keeping the
			// result stable on a second pass.
			for i := range kept {
				if strings.EqualFold(kept[i].Key, "rel") {
					if strings.TrimSpace(kept[i].Val) == "" {
						kept[i].Val = "noopener"
					} else {
						kept[i].Val = "noopener " + kept[i].Val
					}
					hasBlankTarget = false
					break
				}
			}
			if hasBlankTarget {
				kept = append(kept, html.Attribute{Key: "rel", Val: "noopener"})
			}
		}
	}
	// A stable attribute order makes cleaning idempotent: the HTML parser does
	// not preserve the order of attributes in the source, so without this a
	// second pass rewrites an already-clean value and changes its bytes.
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].Key != kept[j].Key {
			return kept[i].Key < kept[j].Key
		}
		return kept[i].Val < kept[j].Val
	})
	n.Attr = kept
}

// flattenURL lowers a URL and removes whitespace and control characters, so a
// scheme split over lines or padded with spaces cannot slip past a prefix
// check.
func flattenURL(value string) string {
	lowered := strings.ToLower(value)
	var cleaned strings.Builder
	for _, r := range lowered {
		if r <= ' ' || r == 0x7f {
			continue
		}
		cleaned.WriteRune(r)
	}
	return cleaned.String()
}

// detach removes a node from its parent without touching its children.
func detach(n *html.Node) {
	parent := n.Parent
	if parent == nil {
		return
	}
	if parent.FirstChild == n {
		parent.FirstChild = n.NextSibling
	}
	if parent.LastChild == n {
		parent.LastChild = n.PrevSibling
	}
	if n.PrevSibling != nil {
		n.PrevSibling.NextSibling = n.NextSibling
	}
	if n.NextSibling != nil {
		n.NextSibling.PrevSibling = n.PrevSibling
	}
	n.Parent, n.PrevSibling, n.NextSibling = nil, nil, nil
}

// attr returns an attribute's value, or "" when it is absent.
func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

// setAttr replaces an attribute's value, adding the attribute if it is not there.
func setAttr(n *html.Node, name, value string) {
	for i := range n.Attr {
		if n.Attr[i].Key == name {
			n.Attr[i].Val = value
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: name, Val: value})
}
