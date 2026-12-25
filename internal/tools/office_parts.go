package tools

import (
	"archive/zip"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/F31/go-pptx/v2/pptx"
	"github.com/beevik/etree"
)

// Only recompress the XML parts we modify. Keep binary media and other
// unknown parts intact, even when editing documents from a different suite.
type officeParts map[string][]byte

func (p officeParts) xml(name string, d *etree.Document) error {
	data, err := d.WriteToBytes()
	if err == nil {
		p[name] = data
	}
	return err
}
func partXML(z *zip.Reader, name string) (*etree.Document, error) {
	f, err := z.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := etree.NewDocument()
	_, err = d.ReadFrom(f)
	if err == nil && d.Root() == nil {
		err = errors.New("missing XML document root")
	}
	return d, err
}
func (b *officeFile) publishParts(z *zip.Reader, p officeParts) error {
	zw := zip.NewWriter(b.out)
	for _, item := range z.File {
		if err := b.ctx.Err(); err != nil {
			return err
		}
		if _, changed := p[item.Name]; !changed {
			if err := zw.Copy(item); err != nil {
				return err
			}
		}
	}
	for name, data := range p {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		if _, err = w.Write(data); err != nil {
			return err
		}
	}
	return zw.Close()
}

type entrance struct {
	id   pptx.ShapeID
	fade bool
}

func (b *officeFile) animate(s *pptx.Slide, o officeOp) error {
	if o.Kind != "fade" && o.Kind != "appear" {
		return errors.New("expected fade or appear")
	}
	if s.HasTiming() {
		return errors.New("cannot replace existing slide timing")
	}
	shapes, err := s.Shapes()
	if err != nil {
		return err
	}
	if o.Shape < 1 || o.Shape > len(shapes) {
		return errors.New("invalid animation shape index")
	}
	if b.animations == nil {
		b.animations = map[string][]entrance{}
	}
	key := strings.TrimPrefix(s.PartName(), "/")
	b.animations[key] = append(b.animations[key], entrance{shapes[o.Shape-1].ID(), o.Kind == "fade"})
	return nil
}

// The library reads timing trees but has no writer. Stage to disk so the
// full compressed presentation never has to be held in memory a second time.
func (b *officeFile) writeAnimated(deck *pptx.Presentation) error {
	tmp, err := os.CreateTemp("", "slides-*.pptx")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	_, err = deck.Write(b.ctx, tmp)
	if err != nil {
		return err
	}
	info, err := tmp.Stat()
	if err != nil {
		return err
	}
	z, err := zip.NewReader(tmp, info.Size())
	if err != nil {
		return err
	}
	parts := officeParts{}
	for name, list := range b.animations {
		if err = b.checkpoint(); err != nil {
			return err
		}
		d, err := partXML(z, name)
		if err != nil {
			return err
		}
		if err = addTiming(d.Root(), list); err != nil {
			return err
		}
		if err = parts.xml(name, d); err != nil {
			return err
		}
	}
	return b.publishParts(z, parts)
}

func child(parent *etree.Element, tag string, attrs ...string) *etree.Element {
	e := parent.CreateElement(tag)
	for i := 0; i < len(attrs); i += 2 {
		e.CreateAttr(attrs[i], attrs[i+1])
	}
	return e
}
func addTiming(slide *etree.Element, list []entrance) error {
	if slide.SelectElement("timing") != nil {
		return errors.New("slide already has timing")
	}
	timing := etree.NewElement("p:timing")
	timing.CreateAttr("xmlns:p", "http://schemas.openxmlformats.org/presentationml/2006/main")
	if ext := slide.SelectElement("extLst"); ext != nil {
		slide.InsertChildAt(ext.Index(), timing)
	} else {
		slide.AddChild(timing)
	}
	id := 0
	node := func(p *etree.Element, attrs ...string) *etree.Element {
		id++
		return child(p, "p:cTn", append([]string{"id", fmt.Sprint(id)}, attrs...)...)
	}
	start := func(n *etree.Element, delay string) { child(child(n, "p:stCondLst"), "p:cond", "delay", delay) }
	root := node(child(child(timing, "p:tnLst"), "p:par"), "dur", "indefinite", "restart", "never", "nodeType", "tmRoot")
	seq := child(child(root, "p:childTnLst"), "p:seq", "concurrent", "1", "nextAc", "seek")
	main := node(seq, "dur", "indefinite", "nodeType", "mainSeq")
	clicks := child(main, "p:childTnLst")
	for _, a := range list {
		click := node(child(clicks, "p:par"), "fill", "hold")
		start(click, "indefinite")
		group := node(child(child(click, "p:childTnLst"), "p:par"), "fill", "hold")
		start(group, "0")
		preset := "1"
		if a.fade {
			preset = "10"
		}
		effect := node(child(child(group, "p:childTnLst"), "p:par"), "presetID", preset, "presetClass", "entr", "presetSubtype", "0", "fill", "hold", "nodeType", "clickEffect")
		start(effect, "0")
		actions := child(effect, "p:childTnLst")
		target := func(e *etree.Element, dur string) *etree.Element {
			behavior := child(e, "p:cBhvr")
			n := node(behavior, "dur", dur, "fill", "hold")
			start(n, "0")
			child(child(behavior, "p:tgtEl"), "p:spTgt", "spid", fmt.Sprint(a.id))
			return behavior
		}
		show := child(actions, "p:set")
		child(child(target(show, "1"), "p:attrNameLst"), "p:attrName").SetText("style.visibility")
		child(child(show, "p:to"), "p:strVal", "val", "visible")
		if a.fade {
			target(child(actions, "p:animEffect", "transition", "in", "filter", "fade"), "500")
		}
	}
	for _, direction := range []string{"Prev", "Next"} {
		cond := child(child(seq, "p:"+strings.ToLower(direction)+"CondLst"), "p:cond", "evt", "on"+direction, "delay", "0")
		child(child(cond, "p:tgtEl"), "p:sldTgt")
	}
	return nil
}
