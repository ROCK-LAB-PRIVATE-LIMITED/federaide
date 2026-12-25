package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

// Operations are applied in order. The output is published only after the
// entire job succeeds. The worker never opens a destination path.
type officeOp struct {
	StyleID                                                               string `json:"style_id,omitempty"`
	RunStyle                                                              string `json:"run_style,omitempty"`
	Shading                                                               string
	Effects                                                               []string
	Align, Wrap, Caption, Highlight, Paper, Orientation, Border, Vertical string
	Underline, Strike, Numbered                                           bool
	Paragraph, Before, After                                              int
	Columns                                                               []int
	LineSpacing                                                           float64 `json:"line_spacing,omitempty"`
	SpaceBefore                                                           *int    `json:"space_before,omitempty"`
	SpaceAfter                                                            *int    `json:"space_after,omitempty"`
	FirstLine                                                             *int    `json:"first_line,omitempty"`
	PageNumber                                                            bool    `json:"page_number,omitempty"`
	Kind, URL, Font, Target, Group, Value, Criteria                       string
	Top, Right, Bottom, Left, Layout, Shape                               int
	Op, Text, Find, Title, Sheet, Cell, End, Color, Fill, Image           string
	Bold, Italic, Numbers                                                 bool
	Level, Size, Slide, To, X, Y, Width, Height                           int
	Rows                                                                  [][]string
}
type officeJob struct {
	Path                    string
	Create                  bool
	Ops                     []officeOp
	Start, End, First, Last int
	PerEnd                  int
}

func officeExt(name string) string {
	switch ext := strings.ToLower(filepath.Ext(name)); ext {
	case ".docx", ".xlsx", ".pptx":
		return ext
	}
	return ""
}

func WriteOffice(ctx context.Context, workspace, kind string, args map[string]any) string {
	feedback := true
	if value, provided := args["feedback"]; provided {
		var ok bool
		if feedback, ok = value.(bool); !ok {
			return i18n.T("office_feedback_type", "Error: feedback must be a boolean")
		}
	}
	name, _ := args["path"].(string)
	action, _ := args["action"].(string)
	out, ok := args["output_path"].(string)
	if !ok && args["output_path"] != nil {
		return "Error: output_path must be a string"
	}
	if action != "edit" && action != "create" {
		return "Error: action must be create or edit"
	}
	if out == "" {
		out = name
	} else if action == "create" {
		return "Error: use path alone for create"
	}
	if officeExt(name) != "."+kind || officeExt(out) != "."+kind {
		return "Error: expected ." + kind + " workspace paths"
	}
	_, src, err := GetSafePath(workspace, name)
	if err != nil {
		return "Error: " + err.Error()
	}
	_, dst, err := GetSafePath(workspace, out)
	if err != nil {
		return "Error: " + err.Error()
	}
	j := officeJob{Path: src, Create: action == "create"}
	raw, err := json.Marshal(args["operations"])
	if err != nil {
		return "Error: invalid Office operations"
	}
	if lowMemoryPDF.Load() && len(raw) > 512<<10 {
		return "Error: split large Office requests into smaller edits on iSH"
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&j.Ops); err != nil {
		return "Error: " + err.Error()
	}
	if len(j.Ops) == 0 {
		return "Error: operations must be a nonempty array"
	}
	err = writeWorkspaceStream(workspace, dst, j.Create || src != dst, func(f *os.File) error {
		if err := runOffice(ctx, workspace, j, f); err != nil {
			return err
		}
		if lowMemoryPDF.Load() {
			info, err := f.Stat()
			if err != nil {
				return err
			}
			if info.Size() > 8<<20 {
				return errors.New("output exceeds iSH Office file budget")
			}
		}
		return ctx.Err()
	})
	if err != nil {
		return "Error: " + err.Error()
	}
	return officeSaveResult(ctx, workspace, dst, len(j.Ops), feedback)
}

func readOffice(ctx context.Context, workspace string, j officeJob) string {
	if j.Start == 0 && j.End == 0 && j.First == 0 && j.Last == 0 {
		j.PerEnd = config.LoadGlobalSettings().ToolOutputContextLines
	}
	var out bytes.Buffer
	if err := runOffice(ctx, workspace, j, &out); err != nil {
		return "Error reading " + j.Path + ": " + err.Error()
	}
	return out.String()
}

// Avoid concurrent memory spikes from parallel agents on iSH.
var officeSlot = make(chan struct{}, 1)

func runOffice(ctx context.Context, workspace string, j officeJob, w io.Writer) error {
	if !lowMemoryPDF.Load() {
		return j.execute(ctx, workspace, w, false)
	}
	select {
	case officeSlot <- struct{}{}:
		defer func() { <-officeSlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if len(data) > 512<<10 {
		return errors.New("Office job exceeds 512 KiB on iSH. Split into smaller edits")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, exe, "--office-worker")
	cmd.Dir = workspace
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = w
	var msg bytes.Buffer
	cmd.Stderr = &msg
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("Office worker: %w %s", err, strings.TrimSpace(msg.String()))
	}
	return ctx.Err()
}

func RunOfficeWorker() int {
	var job officeJob
	data, err := io.ReadAll(io.LimitReader(os.Stdin, (512<<10)+1))
	if err == nil && len(data) > 512<<10 {
		err = errors.New("oversized worker input")
	}
	if err == nil {
		err = json.Unmarshal(data, &job)
	}
	if err == nil {
		err = job.execute(context.Background(), ".", os.Stdout, true)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

type officeFile struct {
	animations     map[string][]entrance
	maxCol, maxRow int // Conservative bounds across the workbook on iSH.
	officeJob
	ctx        context.Context
	low        bool
	root       *os.Root
	src        *os.File
	size       int64
	pkg        *zip.Reader
	out        io.Writer
	preview    strings.Builder
	excerpt    officeExcerpt
	pageLabel  string
	imageBytes int64
	growth     int64
}

func (b *officeFile) checkpoint() error {
	if b.low {
		runtime.GC()
		runtime.Gosched()
	}
	return b.ctx.Err()
}

// Charge replacement expansions across all operations, including repeated
// edits that would otherwise double the text on every pass.
func (b *officeFile) chargeReplacement(text, find, repl string) error {
	if len(repl) > len(find) {
		b.growth += int64(strings.Count(text, find)) * int64(len(repl)-len(find))
		if b.growth > 32<<20 || b.low && b.growth > 1<<20 {
			return errors.New("text replacement expands too much")
		}
	}
	return nil
}

func (b *officeFile) image(name string) ([]byte, string, error) {
	info, err := b.root.Stat(name)
	if err != nil {
		return nil, "", err
	}
	b.imageBytes += info.Size()
	if !info.Mode().IsRegular() || info.Size() > 32<<20 || b.imageBytes > 128<<20 || b.low && (info.Size() > 2<<20 || b.imageBytes > 6<<20) {
		return nil, "", errors.New("expected a bounded local image")
	}
	f, err := b.root.Open(name)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil {
		return nil, "", err
	}
	mime := http.DetectContentType(data)
	if mime != "image/png" && mime != "image/jpeg" {
		return nil, "", errors.New("expected PNG or JPEG")
	}
	return data, mime, nil
}

func (b *officeFile) line(n int, s string) bool {
	if n > 0 && (n < b.Start || b.End > 0 && n > b.End) {
		return true
	}
	budget := 65536
	if b.low {
		budget = 16384
	}
	if b.PerEnd > 0 {
		if n > 0 {
			s = fmt.Sprintf("%d: %s", n, s)
		}
		b.excerpt.add(b.pageLabel+s, min(b.PerEnd, budget/128), budget)
		return true
	}
	if n > 0 {
		fmt.Fprintf(&b.preview, "%d: ", n)
	}
	left := max(0, budget-b.preview.Len())
	if len(s) >= left {
		for left > 0 && left < len(s) && !utf8.RuneStart(s[left]) {
			left--
		}
		b.preview.WriteString(s[:left])
		b.preview.WriteString("\n[Preview truncated. Use start_line or start_page for more.]\n")
		return false
	}
	b.preview.WriteString(s)
	b.preview.WriteByte('\n')
	return true
}
func (b *officeFile) page(n int) bool { return n >= b.First && (b.Last == 0 || n <= b.Last) }

func (j officeJob) checkOperations(low bool) error {
	cells := 0
	for i, op := range j.Ops {
		if op.Size < 0 || op.Size > 400 || op.X < -10000 || op.X > 10000 || op.Y < -10000 || op.Y > 10000 || op.Width < 0 || op.Width > 10000 || op.Height < 0 || op.Height > 10000 {
			return fmt.Errorf("operation %d: invalid size or position", i+1)
		}
		for _, s := range []string{op.Color, op.Fill, op.Border, op.Shading} {
			if s != "" {
				if _, err := hex.DecodeString(s); len(s) != 6 || err != nil {
					return fmt.Errorf("operation %d: use RRGGBB colors", i+1)
				}
			}
		}
		if officeExt(j.Path) == ".docx" {
			if err := op.checkWord(); err != nil {
				return fmt.Errorf("operation %d: %w", i+1, err)
			}
		}
		for _, row := range op.Rows {
			cells += len(row)
		}
		if low && (cells > 12000 || (officeExt(j.Path) != ".xlsx" && cells > 1200)) {
			return errors.New("too many table cells in one iSH request")
		}
	}
	return nil
}

func (j officeJob) execute(ctx context.Context, workspace string, out io.Writer, low bool) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("Office parser failed: %v", r)
		}
	}()
	if err = ctx.Err(); err != nil {
		return err
	}
	if j.Start < 0 || j.First < 0 || j.End < 0 || j.Last < 0 || j.End > 0 && j.Start > j.End || j.Last > 0 && j.First > j.Last {
		return errors.New("invalid preview range")
	}
	if err = j.checkOperations(low); err != nil {
		return err
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	b := &officeFile{officeJob: j, root: root, ctx: ctx, low: low, out: out}
	if !j.Create {
		f, err := root.Open(j.Path)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("expected regular Office file")
		}
		b.src, b.size = f, info.Size()
		if err = b.validate(); err != nil {
			return err
		}
	}
	switch officeExt(j.Path) {
	case ".docx":
		err = b.word()
	case ".xlsx":
		err = b.excel()
	case ".pptx":
		err = b.powerpoint()
	default:
		return errors.New("unsupported Office file")
	}
	if err != nil {
		return err
	}
	if len(j.Ops) == 0 {
		if b.PerEnd > 0 {
			b.finishExcerpt()
		}
		_, err = io.WriteString(out, b.preview.String())
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}

// Bound both inflated XML and structural complexity before loading a DOM.
// Read each part through archive/zip so size mismatches and CRC failures
// are detected before handing the package to a library.
func (b *officeFile) validate() error {
	maxFile, total, nodes, parts := int64(128<<20), uint64(384<<20), 3000000, 16000
	if b.low {
		maxFile, total, nodes, parts = 8<<20, 20<<20, 65000, 1024
	}
	if b.size > maxFile {
		return errors.New("Office file too large for this platform")
	}
	z, err := zip.NewReader(b.src, b.size)
	if err != nil {
		return err
	}
	if len(z.File) > parts {
		return errors.New("too many parts in Office file")
	}
	seen := map[string]bool{}
	for i, f := range z.File {
		if err = b.ctx.Err(); err != nil {
			return err
		}
		name := strings.TrimSuffix(f.Name, "/")
		if name == "" || name == "." || path.Clean(name) != name || !filepath.IsLocal(filepath.FromSlash(name)) || strings.Contains(name, "\\") || seen[name] {
			return errors.New("invalid or duplicate Office part")
		}
		seen[name] = true
		if f.UncompressedSize64 > total {
			return errors.New("Office package exceeds decompression budget")
		}
		total -= f.UncompressedSize64
		if f.FileInfo().IsDir() {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		if b.low && f.UncompressedSize64 > 4<<20 && strings.HasSuffix(name, ".xml") {
			r.Close()
			return errors.New("Office XML part too large on iSH")
		}
		if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels") {
			err = b.scanXML(r, &nodes)
		} else {
			_, err = io.Copy(io.Discard, r)
		}
		r.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if b.low && i%12 == 0 {
			if err = b.checkpoint(); err != nil {
				return err
			}
		}
	}
	main := map[string]string{".xlsx": "xl/workbook.xml", ".docx": "word/document.xml", ".pptx": "ppt/presentation.xml"}[officeExt(b.Path)]
	if !seen[main] || !seen["[Content_Types].xml"] {
		return errors.New("missing Office package parts or incorrect extension")
	}
	b.pkg = z
	return b.checkpoint()
}

func (b *officeFile) scanXML(r io.Reader, nodes *int) error {
	d := xml.NewDecoder(r)
	depth := 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch e := t.(type) {
		case xml.StartElement:
			depth++
			*nodes--
			if depth > 128 || *nodes < 0 {
				return errors.New("Office XML too complex")
			}
			if *nodes%4096 == 0 {
				if err := b.checkpoint(); err != nil {
					return err
				}
			}
			if e.Name.Local == "row" && b.low && officeExt(b.Path) == ".xlsx" {
				for _, a := range e.Attr {
					if a.Name.Local == "r" {
						r, err := strconv.Atoi(a.Value)
						if err != nil || r < 1 || r > 8192 {
							return errors.New("row outside iSH worksheet budget")
						}
						if _, _, err = b.cell("A" + a.Value); err != nil {
							return err
						}
					}
				}
			}
			if e.Name.Local == "c" && officeExt(b.Path) == ".xlsx" {
				for _, a := range e.Attr {
					if a.Name.Local == "r" {
						if _, _, err := b.cell(a.Value); err != nil {
							return err
						}
					}
				}
			}
		case xml.EndElement:
			depth--
		case xml.Directive:
			return errors.New("XML directives are unsupported")
		}
	}
}
