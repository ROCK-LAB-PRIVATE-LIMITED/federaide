package tools

import (
	_ "embed"
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/config"
	"golang.org/x/image/font/sfnt"
)

//go:embed fonts/NotoSansBengali-Regular.ttf
var pdfBengaliTTF []byte

//go:embed fonts/NotoSansDevanagari-Regular.ttf
var pdfDevanagariTTF []byte

var pdfFallbackFonts = [...][]byte{pdfBengaliTTF, pdfDevanagariTTF}

type pdfFontCatalog struct {
	workspace  string
	lowMem     bool
	paths      []string
	scanned    bool
	bundled    [len(pdfFallbackFonts)]*pdfUnicodeFace
	custom     map[*parsedTTF]*pdfUnicodeFace
	local      []*pdfUnicodeFace
	byRune     map[rune]*pdfUnicodeFace
	localSize  int
	probes     int
	noto       notoFallback
	unresolved bool
}

func (fr *fontResolver) unicodeFonts() *pdfFontCatalog {
	if fr.unicode == nil {
		fr.unicode = &pdfFontCatalog{workspace: fr.workspaceDir, lowMem: fr.lowMem, noto: notoFallback{ctx: fr.ctx}}
	}
	return fr.unicode
}

func (c *pdfFontCatalog) customFace(font *parsedTTF) *pdfUnicodeFace {
	if c.custom == nil {
		c.custom = make(map[*parsedTTF]*pdfUnicodeFace)
	}
	if face, ok := c.custom[font]; ok {
		return face
	}
	face := newPDFUnicodeFace(font.raw)
	c.custom[font] = face
	return face
}

func (c *pdfFontCatalog) fontForCluster(text, preferred string) *pdfUnicodeFace {
	char, size := utf8.DecodeRuneInString(text)
	if c.byRune == nil {
		c.byRune = make(map[rune]*pdfUnicodeFace)
	}
	if preferred == "" {
		if face, ok := c.byRune[char]; ok && (size == len(text) || face != nil && face.coversText(text)) {
			return face
		}
	}
	face := c.findFont(char, text)
	if face == nil {
		face = c.noto.fetch(c, char, text, preferred)
	}
	// Keep the cache bounded when a PDF references many unassigned characters.
	if preferred == "" && size == len(text) && len(c.byRune) < 8192 {
		c.byRune[char] = face
	}
	return face
}

func (c *pdfFontCatalog) findFont(char rune, text string) *pdfUnicodeFace {
	for i, fallback := range pdfFallbackFonts {
		if c.bundled[i] == nil {
			c.bundled[i] = newPDFUnicodeFace(fallback)
		}
		if face := c.bundled[i]; face != nil && face.coversText(text) {
			return face
		}
	}
	for _, face := range c.local {
		if face.coversText(text) {
			return face
		}
	}
	if !c.scanned {
		c.scanFonts()
	}
	for i, path := range c.paths {
		if c.probes >= 16384 {
			break
		}
		c.probes++
		if c.lowMem && i%32 == 0 {
			runtime.Gosched()
		}
		if face := c.loadFont(path, char, text); face != nil {
			return c.rememberFont(face)
		}
	}
	return nil
}

func (c *pdfFontCatalog) rememberFont(face *pdfUnicodeFace) *pdfUnicodeFace {
	c.local = append(c.local, face)
	c.localSize += len(face.raw)
	return face
}

func (c *pdfFontCatalog) scanFonts() {
	c.scanned = true
	home := config.HomeDir()
	dirs := []string{filepath.Join(c.workspace, "fonts"), fontsCacheDir(),
		filepath.Join(home, ".local", "share", "fonts"), filepath.Join(home, ".fonts"),
		"/usr/share/fonts", "/usr/local/share/fonts"}
	switch runtime.GOOS {
	case "darwin":
		dirs = append(dirs, filepath.Join(home, "Library", "Fonts"), "/Library/Fonts", "/System/Library/Fonts")
	case "windows":
		if dir := os.Getenv("WINDIR"); dir != "" {
			dirs = append(dirs, filepath.Join(dir, "Fonts"))
		}
		if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
			dirs = append(dirs, filepath.Join(dir, "Microsoft", "Windows", "Fonts"))
		}
	}
	for _, dir := range dirs {
		if len(c.paths) >= 4096 {
			break
		}
		first := len(c.paths)
		_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if len(c.paths) >= 4096 {
				return fs.SkipAll
			}
			if err == nil && !entry.IsDir() {
				switch strings.ToLower(filepath.Ext(entry.Name())) {
				case ".ttf", ".otf", ".ttc", ".otc", ".font":
					c.paths = append(c.paths, path)
				}
			}
			return nil
		})
		paths := c.paths[first:]
		sort.SliceStable(paths, func(i, j int) bool {
			regular := func(path string) bool {
				return strings.Contains(strings.ToLower(filepath.Base(path)), "regular")
			}
			return regular(paths[i]) && !regular(paths[j])
		})
	}
}

func (c *pdfFontCatalog) fontBudget() int {
	if c.lowMem {
		return 16 << 20
	}
	return 64 << 20
}

func (c *pdfFontCatalog) loadFont(path string, char rune, text string) *pdfUnicodeFace {
	budget := c.fontBudget()
	if c.localSize >= budget {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 12 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 12 {
		return nil
	}
	// The sfnt coverage probe reads only the tables it needs through ReaderAt.
	// Load outlines into memory only after finding a face with the target glyph.
	collection, err := sfnt.ParseCollectionReaderAt(f)
	if err != nil {
		return nil
	}
	for i := 0; i < min(collection.NumFonts(), 64); i++ {
		font, err := collection.Font(i)
		if err != nil {
			continue
		}
		gid, err := font.GlyphIndex(nil, char)
		if err != nil || gid == 0 {
			continue
		}
		raw := readPDFSFNT(f, i, info.Size(), budget-c.localSize)
		if face := newPDFUnicodeFace(raw); face != nil && face.coversText(text) {
			return face
		}
	}
	return nil
}

// A collection shares tables across its faces. Extract one SFNT rather than
// loading the entire collection into the iPhone PDF worker.
func readPDFSFNT(f *os.File, face int, fileSize int64, budget int) []byte {
	var header [12]byte
	if _, err := f.ReadAt(header[:], 0); err != nil {
		return nil
	}
	if string(header[:4]) != "ttcf" {
		if fileSize > int64(budget) {
			return nil
		}
		raw := make([]byte, int(fileSize))
		if _, err := f.ReadAt(raw, 0); err == nil {
			return raw
		}
		return nil
	}
	var index [4]byte
	if _, err := f.ReadAt(index[:], 12+4*int64(face)); err != nil {
		return nil
	}
	offset := int64(binary.BigEndian.Uint32(index[:]))
	if _, err := f.ReadAt(header[:], offset); err != nil {
		return nil
	}
	count := int(binary.BigEndian.Uint16(header[4:]))
	if count == 0 || count > 256 || budget < 12+16*count {
		return nil
	}
	dir := make([]byte, 12+16*count)
	copy(dir, header[:])
	if _, err := f.ReadAt(dir[12:], offset+12); err != nil {
		return nil
	}
	size := len(dir)
	for i := 0; i < count; i++ {
		entry := dir[12+16*i:]
		length := int64(binary.BigEndian.Uint32(entry[12:]))
		source := int64(binary.BigEndian.Uint32(entry[8:]))
		if length > int64(budget-size) || source+length > fileSize {
			return nil
		}
		size += (int(length) + 3) &^ 3
		if size > budget {
			return nil
		}
	}
	raw := make([]byte, size)
	copy(raw, dir)
	at := len(dir)
	for i := 0; i < count; i++ {
		entry := raw[12+16*i:]
		length := int(binary.BigEndian.Uint32(entry[12:]))
		source := int64(binary.BigEndian.Uint32(entry[8:]))
		if _, err := f.ReadAt(raw[at:at+length], source); err != nil {
			return nil
		}
		binary.BigEndian.PutUint32(entry[8:], uint32(at))
		at += (length + 3) &^ 3
	}
	return raw
}
