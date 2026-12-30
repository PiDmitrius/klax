package main

import (
	"errors"
	"fmt"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/PiDmitrius/klax/internal/sessfiles"
)

// outLinkRe matches a markdown link or image: optional '!', [label](href) with a
// whitespace-free href.
var outLinkRe = regexp.MustCompile(`(!?)\[([^\]]*)\]\(([^)\s]+)\)`)

// maxOutboundFiles caps how many local files one answer can publish (a budget, not a
// security boundary — confinement does that).
const maxOutboundFiles = 16

// maxInlineFile is the largest linked file stored while an answer is built. All sessions of the
// user wait for that build, so a larger file is stored aside.
const maxInlineFile = 4 << 20

// linkState tells how far the local file links of a text have got; the greatest one counts.
type linkState int

const (
	linksFinal   linkState = iota
	linksRetry             // an outcome could not be recorded: a later build may still publish it
	linksStoring           // a file is being stored: the text is not to be shown yet
)

// rewriteOutboundForUI rewrites an agent answer's local file links to /api/file?ref= capability
// URLs. A link that cannot be confined or snapshotted degrades to its plain label, recorded so that
// it stays text. UI-only.
func (d *daemon) rewriteOutboundForUI(sk, klaxID string, turnSeq int64, md string) (out string, links linkState) {
	if d.uiHub == nil || md == "" || !strings.Contains(md, "](") {
		return md, linksFinal
	}
	// Store first, then liveness: closeSession deletes the session before dropping the runner, so a
	// missing session here means a concurrent close won.
	store := d.sessionStore(sk, klaxID)
	sess := d.store.Get(sk, klaxID)
	if sess == nil {
		return md, linksRetry
	}
	roots := []string{sess.CWD}
	n := 0
	degrade := func(label string) string {
		links = max(links, linksRetry)
		return label
	}
	unpublished := func(key, label string) string {
		if key != "" && store.MarkUnpublished(key) != nil {
			return degrade(label)
		}
		return label
	}
	out = outLinkRe.ReplaceAllStringFunc(md, func(m string) string {
		sub := outLinkRe.FindStringSubmatch(m)
		bang, label, href := sub[1], sub[2], sub[3]
		if isRemoteHref(href) {
			return m // http(s)/data/anchor/already-ours: leave untouched
		}
		if n >= maxOutboundFiles {
			return label
		}
		key, keyOK := outboundKey(turnSeq, href, sess.CWD)
		link := uiLinkKey{sk: sk, klaxID: klaxID, link: key}
		aside := d.uiHub.linkAside(link)
		if aside == linksStoring { // the original may have changed or gone since
			n++
			links = linksStoring
			return label
		}
		if keyOK {
			if stored, ok := store.SourceStored(key); ok {
				if stored == "" {
					return label
				}
				if out, ok := d.storedHref(store, sk, klaxID, stored, bang, label); ok {
					n++
					return out
				}
				return degrade(label)
			}
		}
		if aside == linksRetry {
			return degrade(label)
		}
		// Not snapshotted yet: the one point the original is read, and where confinement applies.
		real, ok := resolveInRoot(href, sess.CWD, roots)
		if !ok {
			return unpublished(key, label) // missing / outside any root / malformed: text, never a dead link
		}
		src, fi, err := openRegular(real)
		if err != nil {
			return unpublished(key, label)
		}
		if fi.Size() > maxInlineFile {
			n++
			links = linksStoring
			d.storeAside(store, link, src)
			return label
		}
		stored, token, err := d.storeLinked(store, link, src)
		if err != nil {
			return unpublished(key, label) // a link that cannot be re-resolved later is not published
		}
		n++
		return renderHref(store, stored, token, bang, label)
	})
	return out, links
}

// openRegular opens a linked file for reading. A pipe is refused: neither its opening nor its reading
// would end by itself.
func openRegular(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = errors.New("not a regular file: " + path)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}

// storeLinked snapshots an open linked file, closes it and publishes the snapshot under its link.
func (d *daemon) storeLinked(store *sessfiles.Store, link uiLinkKey, src *os.File) (stored, token string, err error) {
	defer src.Close()
	stored, fi, err := store.Adopt(src)
	if err != nil {
		return "", "", err
	}
	// Token, turn mapping and content identity are one durable write, not three.
	token, err = d.commitLink(store, link.sk, link.klaxID, sessfiles.LinkRecord{
		Blob: stored, Name: sessfiles.DisplayName(stored),
		ContentType: mime.TypeByExtension(filepath.Ext(stored)),
		Source:      link.link, SeenPath: src.Name(), SeenInfo: fi,
	})
	return stored, token, err
}

// storeAside stores a linked file in the background, one at a time, and then has the session built
// again. When not even the outcome can be recorded, the link stays text until klax restarts.
func (d *daemon) storeAside(store *sessfiles.Store, link uiLinkKey, src *os.File) {
	h := d.uiHub
	h.setLinkAside(link, linksStoring)
	go func() {
		h.asideMu.Lock()
		defer h.asideMu.Unlock()
		_, _, err := d.storeLinked(store, link, src)
		if err != nil {
			err = store.MarkUnpublished(link.link)
		}
		if err == nil {
			h.setLinkAside(link, linksFinal)
		} else {
			h.setLinkAside(link, linksRetry)
		}
		d.broadcastSessions(link.sk)
	}()
}

// storedHref renders an already-published blob as its markdown link.
func (d *daemon) storedHref(store *sessfiles.Store, sk string, klaxID string, stored, bang, label string) (string, bool) {
	token, err := d.fileToken(store, sk, klaxID, stored, sessfiles.DisplayName(stored), mime.TypeByExtension(filepath.Ext(stored)))
	if err != nil {
		return "", false
	}
	return renderHref(store, stored, token, bang, label), true
}

// renderHref builds the capability URL, with image dimensions read from the blob.
func renderHref(store *sessfiles.Store, stored, token, bang, label string) string {
	href := "/api/file?ref=" + url.QueryEscape(token)
	if bang == "!" {
		if w, h := imageDimensions(store.Path(stored)); w > 0 && h > 0 {
			href += fmt.Sprintf("&w=%d&h=%d", w, h)
		}
	}
	return bang + "[" + label + "](" + href + ")"
}

// isRemoteHref reports hrefs we must not treat as local files: remote schemes, data
// URIs, protocol-relative, anchors, and our own already-minted /api/ URLs.
func isRemoteHref(href string) bool {
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(href, "/api/") {
		return true
	}
	l := strings.ToLower(href)
	for _, p := range []string{"http://", "https://", "data:", "mailto:", "//"} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

// outboundKey identifies one turn's reference to one file: "<turnSeq>:<absolute path>".
func outboundKey(turnSeq int64, href, cwd string) (string, bool) {
	p, ok := outboundPath(href, cwd)
	if !ok {
		return "", false
	}
	return strconv.FormatInt(turnSeq, 10) + ":" + p, true
}

// outboundPath resolves an href to the absolute path it names, by path arithmetic alone — no
// filesystem access, so it still answers for a file that has since been deleted. It is the single
// definition of which path an href means, shared by the durable key and by resolveInRoot.
func outboundPath(href, cwd string) (string, bool) {
	dec, err := url.PathUnescape(href)
	if err != nil {
		dec = href
	}
	if strings.HasPrefix(dec, "~") || strings.HasPrefix(strings.ToLower(dec), "file:") {
		return "", false
	}
	if strings.IndexFunc(dec, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", false
	}
	if i := strings.IndexByte(dec, '#'); i >= 0 {
		dec = dec[:i]
	}
	if dec == "" {
		return "", false
	}
	if filepath.IsAbs(dec) {
		return filepath.Clean(dec), true
	}
	if cwd == "" {
		return "", false
	}
	return filepath.Join(cwd, dec), true
}

// resolveInRoot resolves href to a symlink-resolved path inside a root. Requires the file to exist,
// so it is used only when adopting.
func resolveInRoot(href, cwd string, roots []string) (string, bool) {
	p, ok := outboundPath(href, cwd)
	if !ok {
		return "", false
	}
	if !pathInRoots(p, roots...) {
		return "", false
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false
	}
	return real, true
}
