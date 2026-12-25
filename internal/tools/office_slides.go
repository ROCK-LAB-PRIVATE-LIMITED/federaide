package tools

import (
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"

	"github.com/F31/go-pptx/v2/pptx"
)

func (b *officeFile) powerpoint() error {
	var deck *pptx.Presentation
	var err error
	if b.Create {
		deck, err = pptx.New()
	} else {
		deck, err = pptx.OpenReader(b.src, b.size)
	}
	if err != nil {
		return err
	}
	defer deck.Close()
	if len(b.Ops) == 0 {
		slides, err := deck.Slides()
		if err != nil {
			return err
		}
		canvas, _ := deck.SlideSize()
		for i, s := range slides {
			if !b.page(i + 1) {
				continue
			}
			b.pageLabel = ""
			if !b.line(0, fmt.Sprintf("Slide %d [%.1fx%.1f pt]", i+1, float64(canvas.Width)/12700, float64(canvas.Height)/12700)) {
				break
			}
			shapes, err := s.Shapes()
			if err != nil {
				return err
			}
			for index, shape := range shapes {
				b.pageLabel = fmt.Sprintf("S%d.%d ", i+1, index+1)
				info := fmt.Sprintf("shape=%d %s", index+1, shape.Kind())
				if rect, e := shape.Bounds(); e == nil {
					info += fmt.Sprintf(" x=%.1f y=%.1f w=%.1f h=%.1f pt", float64(rect.X)/12700, float64(rect.Y)/12700, float64(rect.W)/12700, float64(rect.H)/12700)
					if canvas.Width > 0 && canvas.Height > 0 && (rect.X < 0 || rect.Y < 0 || rect.Right() > canvas.Width || rect.Bottom() > canvas.Height) {
						info += " [outside_slide]"
					}
				}
				if alt := shape.AltText(); alt != "" {
					info += fmt.Sprintf(" alt=%q", alt)
				}
				if !b.line(0, info) {
					return nil
				}
				err = b.slideFrames(shapes[index:index+1], func(tf *pptx.TextFrame) error {
					paras, err := tf.Paragraphs()
					if err != nil {
						return err
					}
					for _, p := range paras {
						text, err := p.Text()
						if err != nil {
							return err
						}
						if !b.line(0, text) {
							return io.EOF
						}
					}
					return nil
				})
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
			}
			b.pageLabel = fmt.Sprintf("S%d ", i+1)
			notes, err := s.SpeakerNotesText()
			if err != nil {
				return err
			}
			if notes != "" && !b.line(0, "Notes: "+notes) {
				break
			}
			if err = b.checkpoint(); err != nil {
				return err
			}
		}
		return nil
	}
	for i, op := range b.Ops {
		if err = b.checkpoint(); err != nil {
			return err
		}
		if err = b.applySlide(deck, op); err != nil {
			return fmt.Errorf("operation %d: %w", i+1, err)
		}
	}
	slides, err := deck.Slides()
	if err != nil {
		return err
	}
	if len(slides) == 0 {
		return errors.New("a deck needs at least one slide")
	}
	if len(b.animations) > 0 {
		return b.writeAnimated(deck)
	}
	_, err = deck.Write(b.ctx, b.out)
	return err
}

func (b *officeFile) slideFrames(shapes []pptx.Shape, visit func(*pptx.TextFrame) error) error {
	for _, shape := range shapes {
		switch s := shape.(type) {
		case *pptx.AutoShape:
			tf, err := s.TextFrame()
			if errors.Is(err, pptx.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if err = visit(tf); err != nil {
				return err
			}
		case *pptx.GroupShape:
			children, err := s.Children()
			if err != nil {
				return err
			}
			if err = b.slideFrames(children, visit); err != nil {
				return err
			}
		case *pptx.TableShape:
			rows, err := s.RowCount()
			if err != nil {
				return err
			}
			cols, err := s.ColumnCount()
			if err != nil {
				return err
			}
			for r := 0; r < rows; r++ {
				for c := 0; c < cols; c++ {
					if (r*cols+c)%16 == 0 {
						if err := b.checkpoint(); err != nil {
							return err
						}
					}
					cell, err := s.Cell(r, c)
					if err != nil {
						return err
					}
					tf, err := cell.TextFrame()
					if err != nil {
						return err
					}
					if err = visit(tf); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func slideText(s *pptx.Slide, text string, x, y, w, h int64, o officeOp) error {
	box, err := s.AddTextBox(pptx.TextBoxSpec{X: x, Y: y, Width: w, Height: h, Text: text})
	if err != nil {
		return err
	}
	tf, err := box.TextFrame()
	if err != nil {
		return err
	}
	paras, err := tf.Paragraphs()
	if err != nil {
		return err
	}
	style := pptx.FontStyle{Bold: pptx.NewOptional(o.Bold), Italic: pptx.NewOptional(o.Italic)}
	if o.Size > 0 {
		style.Size = pptx.NewOptional(pptx.FontSize(o.Size))
	}
	if o.Color != "" {
		style.Color = pptx.NewOptional(pptx.ColorSpec{RGB: o.Color})
	}
	for _, p := range paras {
		runs, err := p.Runs()
		if err != nil {
			return err
		}
		for _, run := range runs {
			if err = run.SetFont(style); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *officeFile) applySlide(deck *pptx.Presentation, o officeOp) error {
	if o.Op == "theme" {
		theme, err := deck.Theme()
		if err != nil {
			return err
		}
		if o.Color != "" {
			if err = theme.SetColors(pptx.ThemeColors{Accent1: pptx.ColorSpec{RGB: o.Color}}); err != nil {
				return err
			}
		}
		if o.Font != "" {
			slot := pptx.ThemeFontSlots{Latin: o.Font}
			return theme.SetFonts(pptx.ThemeFonts{Major: slot, Minor: slot})
		}
		if o.Color == "" {
			return errors.New("theme needs color or font")
		}
		return nil
	}
	if o.Op == "slide" {
		layouts, err := deck.Layouts()
		if err != nil {
			return err
		}
		if len(layouts) == 0 {
			return errors.New("no slide layouts")
		}
		size, err := deck.SlideSize()
		if err != nil {
			return err
		}
		if o.Layout < 0 || o.Layout > len(layouts) {
			return fmt.Errorf("layout must be 1 to %d", len(layouts))
		}
		layout := layouts[max(0, o.Layout-1)]
		var s *pptx.Slide
		if o.Layout > 0 {
			s, err = deck.AddSlideWithPlaceholders(layout)
		} else {
			s, err = deck.AddSlide(layout)
		}
		if err != nil {
			return err
		}
		// Use the template's own geometry and typography when an explicit
		// layout provides title and content placeholders.
		if o.Layout != 0 {
			slots, err := s.Placeholders()
			if err != nil {
				return err
			}
			for _, slot := range slots {
				a, ok := slot.Shape.(*pptx.AutoShape)
				if !ok {
					continue
				}
				var value *string
				switch slot.Type {
				case "title", "ctrTitle":
					value = &o.Title
				case "body", "obj", "subTitle":
					value = &o.Text
				default:
					continue
				}
				if *value == "" {
					continue
				}
				tf, err := a.TextFrame()
				if err != nil {
					return err
				}
				if err = tf.SetPlainText(*value); err != nil {
					return err
				}
				*value = ""
			}
		}
		w, h := int64(size.Width), int64(size.Height)
		if o.Title != "" {
			if err = slideText(s, o.Title, w/20, h/16, w*9/10, h/6, officeOp{Bold: true, Size: 32, Color: "17446A"}); err != nil {
				return err
			}
		}
		if o.Text != "" {
			return slideText(s, o.Text, w/20, h/4, w*9/10, h*7/10, officeOp{Size: 20, Color: "25394B"})
		}
		return nil
	}
	slides, err := deck.Slides()
	if err != nil {
		return err
	}
	if o.Slide < 1 || o.Slide > len(slides) {
		return errors.New("slide is 1-based and must exist")
	}
	s := slides[o.Slide-1]
	const pt = 12700
	x, y, w, h := int64(o.X)*pt, int64(o.Y)*pt, int64(o.Width)*pt, int64(o.Height)*pt
	switch o.Op {
	case "animation":
		return b.animate(s, o)
	case "transition":
		spec := pptx.TransitionSpec{Type: pptx.TransitionType(o.Kind)}
		if o.Kind == "push" || o.Kind == "wipe" {
			spec.Dir = pptx.DirLeft
		}
		return s.SetTransition(spec)
	case "background":
		if o.Image != "" {
			data, mime, err := b.image(o.Image)
			if err != nil {
				return err
			}
			return s.SetBackground(b.ctx, pptx.BackgroundSpec{Image: &pptx.BackgroundImage{Source: pptx.BytesMedia(data, mime), AltText: o.Text}})
		}
		if o.Fill == "" {
			return errors.New("background needs fill or image")
		}
		return s.SetBackground(b.ctx, pptx.BackgroundSpec{Fill: &pptx.FillSpec{Kind: pptx.FillSolid, Color: pptx.ColorSpec{RGB: o.Fill}}})
	case "shape":
		switch o.Kind {
		case "rect", "roundRect", "ellipse", "triangle", "rightArrow", "star5":
		default:
			return errors.New("unknown shape kind")
		}
		a, err := s.AddAutoShape(pptx.AutoShapeSpec{Geometry: o.Kind, X: x, Y: y, Width: w, Height: h, Text: o.Text})
		if err != nil {
			return err
		}
		if o.Fill != "" {
			return a.SetFill(pptx.FillSpec{Kind: pptx.FillSolid, Color: pptx.ColorSpec{RGB: o.Fill}})
		}
		return nil
	case "replace":
		if o.Find == "" {
			return errors.New("find is required")
		}
		shapes, err := s.Shapes()
		if err != nil {
			return err
		}
		count := 0
		err = b.slideFrames(shapes, func(tf *pptx.TextFrame) error {
			paras, err := tf.Paragraphs()
			if err != nil {
				return err
			}
			for _, p := range paras {
				text, err := p.Text()
				if err != nil {
					return err
				}
				if err = b.chargeReplacement(text, o.Find, o.Text); err != nil {
					return err
				}
			}
			result, err := tf.ReplaceText(o.Find, o.Text)
			count += result.Replaced
			return err
		})
		if err != nil {
			return err
		}
		if count == 0 {
			return errors.New("slide text not found")
		}
		return nil
	case "notes":
		return s.SetSpeakerNotes(o.Text)
	case "delete":
		return deck.RemoveSlide(s.ID())
	case "move":
		if o.To < 1 || o.To > len(slides) {
			return errors.New("invalid destination slide")
		}
		return deck.MoveSlide(s.ID(), o.To-1)
	case "text":
		return slideText(s, o.Text, x, y, w, h, o)
	case "table":
		_, err = s.AddTable(b.ctx, pptx.TableSpec{X: x, Y: y, Width: w, Height: h, Rows: o.Rows})
		return err
	case "chart":
		if len(o.Rows) < 2 || len(o.Rows[0]) < 2 {
			return errors.New("chart needs headers and categories")
		}
		ct := pptx.ChartBar
		switch o.Kind {
		case "", "column":
		case "pie":
			ct = pptx.ChartPie
		case "area":
			ct = pptx.ChartArea
		case "line":
			ct = pptx.ChartLine
		default:
			return errors.New("unknown chart kind")
		}
		spec := pptx.ChartSpec{Type: ct, Title: o.Title, X: x, Y: y, Width: w, Height: h}
		for _, header := range o.Rows[0][1:] {
			spec.Series = append(spec.Series, pptx.ChartSeries{Name: header})
		}
		for _, row := range o.Rows[1:] {
			if len(row) != len(o.Rows[0]) {
				return errors.New("inconsistent chart columns")
			}
			spec.Categories = append(spec.Categories, row[0])
			for i, v := range row[1:] {
				n, err := strconv.ParseFloat(v, 64)
				if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
					return errors.New("chart values must be numeric")
				}
				spec.Series[i].Values = append(spec.Series[i].Values, n)
			}
		}
		_, err = s.AddChart(b.ctx, spec)
		return err
	case "image":
		data, mime, err := b.image(o.Image)
		if err != nil {
			return err
		}
		_, err = s.AddPicture(b.ctx, pptx.BytesMedia(data, mime), pptx.PictureSpec{X: x, Y: y, Width: w, Height: h, Fit: pptx.FitContain, AltText: o.Text})
		return err
	}
	return fmt.Errorf("unknown PPTX operation %q", o.Op)
}
