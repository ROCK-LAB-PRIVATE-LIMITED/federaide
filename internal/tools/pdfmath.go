package tools

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

type vecGlyphSpec struct {
	w      float64 // advance width in 1000-unit em space
	bold   bool    // slightly heavier stroke (e.g. uppercase / large ops)
	path   string  // M x y | L x y | C x1 y1 x2 y2 x3 y3 | Z | D cx cy r
	isOp   bool
	isRel  bool
	isLg   bool
	limits bool
}

var latexVecGlyphs = map[string]vecGlyphSpec{
	// Uppercase Greek (cap=700)
	"Gamma":   {w: 580, bold: true, path: "M 110 0 L 110 700 L 500 700"},
	"Delta":   {w: 680, bold: true, path: "M 70 0 L 340 700 L 610 0 Z"},
	"Theta":   {w: 740, bold: true, path: "M 370 700 C 170 700 80 540 80 350 C 80 160 170 0 370 0 C 570 0 660 160 660 350 C 660 540 570 700 370 700 Z M 220 350 L 520 350"},
	"Lambda":  {w: 680, bold: true, path: "M 70 0 L 340 700 L 610 0"},
	"Xi":      {w: 620, bold: true, path: "M 90 700 L 530 700 M 140 360 L 480 360 M 90 0 L 530 0"},
	"Pi":      {w: 720, bold: true, path: "M 120 0 L 120 700 L 600 700 L 600 0"},
	"Sigma":   {w: 640, bold: true, path: "M 550 700 L 90 700 L 350 350 L 90 0 L 550 0"},
	"Upsilon": {w: 680, bold: true, path: "M 340 0 L 340 340 L 110 700 M 340 340 L 570 700"},
	"Phi":     {w: 740, bold: true, path: "M 370 720 L 370 -20 M 370 560 C 180 560 100 460 100 350 C 100 240 180 140 370 140 C 560 140 640 240 640 350 C 640 460 560 560 370 560 Z"},
	"Psi":     {w: 740, bold: true, path: "M 370 700 L 370 0 M 120 620 C 120 240 620 240 620 620"},
	"Omega":   {w: 760, bold: true, path: "M 80 0 L 250 0 C 100 180 100 700 380 700 C 660 700 660 180 510 0 L 680 0"},

	// Lowercase Greek (x-height=500, desc=-200)
	"alpha":      {w: 610, path: "M 540 460 C 430 180 350 0 220 0 C 100 0 70 130 70 250 C 70 400 150 500 260 500 C 380 500 430 290 470 120 C 490 30 520 0 570 20"},
	"beta":       {w: 580, path: "M 110 -180 L 110 520 C 110 670 230 720 350 720 C 460 720 510 650 510 570 C 510 470 410 420 260 400 C 440 390 530 300 530 180 C 530 60 420 0 280 0 C 200 0 150 30 110 80"},
	"gamma":      {w: 520, path: "M 60 430 C 100 500 160 500 210 360 L 290 60 C 310 -10 280 -190 250 -190 C 220 -190 220 -50 270 60 L 470 500"},
	"delta":      {w: 520, path: "M 420 670 C 320 730 160 680 200 560 C 250 420 460 360 460 180 C 460 50 350 0 240 0 C 120 0 60 90 60 210 C 60 340 160 420 320 420"},
	"epsilon":    {w: 480, path: "M 410 440 C 340 510 120 510 120 370 C 120 280 230 260 320 260 M 320 260 C 180 260 90 200 90 110 C 90 0 300 -10 410 70"},
	"varepsilon": {w: 480, path: "M 410 440 C 340 510 120 510 120 370 C 120 280 230 260 320 260 M 320 260 C 180 260 90 200 90 110 C 90 0 300 -10 410 70"},
	"zeta":       {w: 480, path: "M 120 640 C 220 700 360 680 410 640 C 210 480 80 290 80 130 C 80 10 190 -20 310 -30 C 410 -40 420 -170 290 -190"},
	"eta":        {w: 560, path: "M 60 420 C 110 500 160 500 160 390 L 160 0 M 160 320 C 210 460 320 500 390 500 C 460 500 480 430 480 330 L 480 -180"},
	"theta":      {w: 520, path: "M 260 690 C 130 690 80 540 80 340 C 80 140 130 0 260 0 C 390 0 440 140 440 340 C 440 540 390 690 260 690 Z M 85 350 L 435 350"},
	"vartheta":   {w: 520, path: "M 260 690 C 130 690 80 540 80 340 C 80 140 130 0 260 0 C 390 0 440 140 440 340 C 440 540 390 690 260 690 Z M 85 350 L 435 350"},
	"iota":       {w: 320, path: "M 170 490 L 140 120 C 130 20 180 0 250 20"},
	"kappa":      {w: 560, path: "M 110 490 L 110 0 M 470 490 L 130 220 L 490 0"},
	"lambda":     {w: 560, path: "M 95 680 C 155 710 215 660 255 530 L 460 0 M 270 390 L 85 0"},
	"mu":         {w: 600, path: "M 120 490 L 120 -180 M 120 150 C 150 20 240 0 320 0 C 390 0 440 60 460 150 L 460 490 M 460 150 C 460 30 490 0 540 20"},
	"nu":         {w: 520, path: "M 70 460 C 120 500 150 470 160 360 L 190 0 C 340 160 440 340 440 490"},
	"xi":         {w: 480, path: "M 130 660 C 230 710 350 690 380 640 C 220 590 150 510 190 430 C 220 370 330 370 330 370 C 140 350 80 230 100 120 C 120 10 230 -10 340 -30 C 420 -45 420 -170 290 -190"},
	"pi":         {w: 600, path: "M 50 420 C 90 480 140 490 220 490 L 540 490 M 210 490 L 160 0 M 410 490 L 410 90 C 410 10 460 -10 520 30"},
	"varpi":      {w: 660, path: "M 80 490 L 580 490 M 220 490 C 150 370 120 220 140 100 C 160 0 270 0 330 120 C 390 0 500 0 520 100 C 540 220 510 370 440 490"},
	"rho":        {w: 530, path: "M 120 -180 L 120 260 C 120 420 220 500 330 500 C 430 500 470 400 470 270 C 470 110 370 0 240 0 C 170 0 130 40 120 100"},
	"varrho":     {w: 530, path: "M 120 -180 L 120 260 C 120 420 220 500 330 500 C 430 500 470 400 470 270 C 470 110 370 0 240 0 C 170 0 130 40 120 100"},
	"sigma":      {w: 600, path: "M 540 490 L 290 490 C 140 490 60 370 60 220 C 60 80 150 0 270 0 C 400 0 460 110 460 240 C 460 360 390 460 290 490"},
	"varsigma":   {w: 480, path: "M 420 450 C 330 520 120 500 120 300 C 120 110 220 20 350 0 C 430 -15 440 -150 320 -180"},
	"tau":        {w: 480, path: "M 50 430 C 90 485 140 490 220 490 L 440 490 M 250 490 L 220 100 C 210 10 270 -10 340 25"},
	"upsilon":    {w: 540, path: "M 60 440 C 110 500 150 470 150 360 L 140 150 C 135 40 200 0 290 0 C 400 0 460 120 460 290 C 460 400 430 470 390 490"},
	"phi":        {w: 600, path: "M 300 -180 L 300 650 M 300 490 C 150 490 80 380 80 250 C 80 110 150 0 300 0 C 450 0 520 110 520 250 C 520 380 450 490 300 490 Z"},
	"varphi":     {w: 600, path: "M 300 -180 L 300 650 M 300 490 C 150 490 80 380 80 250 C 80 110 150 0 300 0 C 450 0 520 110 520 250 C 520 380 450 490 300 490 Z"},
	"chi":        {w: 560, path: "M 70 450 C 130 510 180 480 230 330 L 340 -40 C 370 -150 410 -180 470 -140 M 470 490 L 70 -160"},
	"psi":        {w: 640, path: "M 320 660 L 320 -180 M 70 420 C 110 500 150 460 150 310 C 150 90 230 0 320 0 C 410 0 500 90 520 310 C 530 440 510 490 470 490"},
	"omega":      {w: 700, path: "M 210 490 C 100 410 60 260 60 140 C 60 40 120 0 200 0 C 280 0 330 70 350 180 C 370 70 420 0 500 0 C 580 0 640 40 640 140 C 640 260 600 410 490 490 M 350 180 L 350 310"},

	// Math & Science Symbols
	"partial":        {w: 540, path: "M 140 620 C 230 720 430 710 440 490 C 450 320 440 160 390 70 C 340 -10 220 -10 140 20 C 60 60 50 180 90 270 C 140 370 290 390 430 300"},
	"nabla":          {w: 680, bold: true, path: "M 70 670 L 610 670 L 340 0 Z"},
	"infty":          {w: 760, path: "M 380 260 C 270 440 70 430 70 260 C 70 90 270 80 380 260 C 490 440 690 430 690 260 C 690 90 490 80 380 260"},
	"forall":         {w: 640, path: "M 80 680 L 320 0 L 560 680 M 180 390 L 460 390"},
	"exists":         {w: 540, path: "M 90 680 L 450 680 L 450 0 L 90 0 M 140 340 L 450 340"},
	"emptyset":       {w: 620, path: "M 310 600 C 150 600 80 470 80 300 C 80 130 150 0 310 0 C 470 0 540 130 540 300 C 540 470 470 600 310 600 Z M 100 -40 L 520 640"},
	"varnothing":     {w: 620, path: "M 310 600 C 150 600 80 470 80 300 C 80 130 150 0 310 0 C 470 0 540 130 540 300 C 540 470 470 600 310 600 Z M 100 -40 L 520 640"},
	"angle":          {w: 620, path: "M 540 520 L 80 40 L 560 40"},
	"prime":          {w: 240, path: "M 160 720 L 80 460"},
	"circ":           {w: 440, isOp: true, path: "M 220 400 C 140 400 90 350 90 270 C 90 190 140 140 220 140 C 300 140 350 190 350 270 C 350 350 300 400 220 400 Z"},
	"degree":         {w: 380, path: "M 190 700 C 120 700 80 660 80 590 C 80 520 120 480 190 480 C 260 480 300 520 300 590 C 300 660 260 700 190 700 Z"},
	"bullet":         {w: 440, isOp: true, path: "D 220 270 95"},
	"cdot":           {w: 300, isOp: true, path: "D 150 280 52"},
	"times":          {w: 560, isOp: true, path: "M 110 450 L 450 110 M 450 450 L 110 110"},
	"div":            {w: 560, isOp: true, path: "M 80 280 L 480 280 D 280 440 42 D 280 120 42"},
	"pm":             {w: 560, isOp: true, path: "M 100 380 L 460 380 M 280 560 L 280 200 M 100 60 L 460 60"},
	"mp":             {w: 560, isOp: true, path: "M 100 500 L 460 500 M 100 220 L 460 220 M 280 400 L 280 40"},
	"otimes":         {w: 680, isOp: true, path: "M 340 540 C 180 540 80 440 80 280 C 80 120 180 20 340 20 C 500 20 600 120 600 280 C 600 440 500 540 340 540 Z M 160 460 L 520 100 M 520 460 L 160 100"},
	"oplus":          {w: 680, isOp: true, path: "M 340 540 C 180 540 80 440 80 280 C 80 120 180 20 340 20 C 500 20 600 120 600 280 C 600 440 500 540 340 540 Z M 90 280 L 590 280 M 340 530 L 340 30"},
	"cap":            {w: 580, isOp: true, path: "M 100 0 L 100 320 C 100 560 480 560 480 320 L 480 0"},
	"cup":            {w: 580, isOp: true, path: "M 100 500 L 100 180 C 100 -40 480 -40 480 180 L 480 500"},
	"wedge":          {w: 560, isOp: true, path: "M 90 40 L 280 480 L 470 40"},
	"land":           {w: 560, isOp: true, path: "M 90 40 L 280 480 L 470 40"},
	"vee":            {w: 560, isOp: true, path: "M 90 480 L 280 40 L 470 480"},
	"lor":            {w: 560, isOp: true, path: "M 90 480 L 280 40 L 470 480"},
	"neg":            {w: 560, path: "M 80 340 L 480 340 L 480 140"},
	"lnot":           {w: 560, path: "M 80 340 L 480 340 L 480 140"},
	"leq":            {w: 580, isRel: true, path: "M 480 530 L 100 350 L 480 170 M 100 50 L 480 50"},
	"le":             {w: 580, isRel: true, path: "M 480 530 L 100 350 L 480 170 M 100 50 L 480 50"},
	"geq":            {w: 580, isRel: true, path: "M 100 530 L 480 350 L 100 170 M 100 50 L 480 50"},
	"ge":             {w: 580, isRel: true, path: "M 100 530 L 480 350 L 100 170 M 100 50 L 480 50"},
	"neq":            {w: 580, isRel: true, path: "M 90 360 L 490 360 M 90 200 L 490 200 M 400 520 L 180 40"},
	"ne":             {w: 580, isRel: true, path: "M 90 360 L 490 360 M 90 200 L 490 200 M 400 520 L 180 40"},
	"equiv":          {w: 580, isRel: true, path: "M 90 410 L 490 410 M 90 280 L 490 280 M 90 150 L 490 150"},
	"approx":         {w: 580, isRel: true, path: "M 80 340 C 160 440 240 440 290 350 C 340 260 420 260 500 360 M 80 180 C 160 280 240 280 290 190 C 340 100 420 100 500 200"},
	"sim":            {w: 580, isRel: true, path: "M 80 270 C 160 390 240 390 290 280 C 340 170 420 170 500 290"},
	"cong":           {w: 580, isRel: true, path: "M 80 390 C 160 490 240 490 290 400 C 340 310 420 310 500 410 M 90 220 L 490 220 M 90 100 L 490 100"},
	"propto":         {w: 640, isRel: true, path: "M 560 420 C 440 420 360 280 280 180 C 200 80 80 100 80 260 C 80 420 200 440 280 340 C 360 240 440 100 560 100"},
	"perp":           {w: 580, isRel: true, path: "M 90 40 L 490 40 M 290 40 L 290 540"},
	"in":             {w: 580, isRel: true, path: "M 480 500 L 270 500 C 100 500 100 50 270 50 L 480 50 M 145 275 L 480 275"},
	"notin":          {w: 580, isRel: true, path: "M 480 500 L 270 500 C 100 500 100 50 270 50 L 480 50 M 145 275 L 480 275 M 420 550 L 160 0"},
	"subset":         {w: 580, isRel: true, path: "M 480 500 L 270 500 C 100 500 100 60 270 60 L 480 60"},
	"subseteq":       {w: 580, isRel: true, path: "M 480 530 L 270 530 C 100 530 100 150 270 150 L 480 150 M 110 40 L 480 40"},
	"supset":         {w: 580, isRel: true, path: "M 100 500 L 310 500 C 480 500 480 60 310 60 L 100 60"},
	"supseteq":       {w: 580, isRel: true, path: "M 100 530 L 310 530 C 480 530 480 150 310 150 L 100 150 M 100 40 L 470 40"},
	"to":             {w: 760, isRel: true, path: "M 80 280 L 680 280 M 530 410 L 680 280 L 530 150"},
	"rightarrow":     {w: 760, isRel: true, path: "M 80 280 L 680 280 M 530 410 L 680 280 L 530 150"},
	"longrightarrow": {w: 960, isRel: true, path: "M 80 280 L 880 280 M 730 410 L 880 280 L 730 150"},
	"leftarrow":      {w: 760, isRel: true, path: "M 680 280 L 80 280 M 230 410 L 80 280 L 230 150"},
	"leftrightarrow": {w: 780, isRel: true, path: "M 80 280 L 700 280 M 220 400 L 80 280 L 220 160 M 560 400 L 700 280 L 560 160"},
	"mapsto":         {w: 780, isRel: true, path: "M 100 380 L 100 180 M 100 280 L 700 280 M 550 410 L 700 280 L 550 150"},
	"uparrow":        {w: 480, path: "M 240 0 L 240 680 M 110 530 L 240 680 L 370 530"},
	"downarrow":      {w: 480, path: "M 240 680 L 240 0 M 110 150 L 240 0 L 370 150"},
	"Rightarrow":     {w: 780, isRel: true, path: "M 80 350 L 620 350 M 80 210 L 620 210 M 510 440 L 700 280 L 510 120"},
	"implies":        {w: 780, isRel: true, path: "M 80 350 L 620 350 M 80 210 L 620 210 M 510 440 L 700 280 L 510 120"},
	"Leftarrow":      {w: 780, isRel: true, path: "M 700 350 L 160 350 M 700 210 L 160 210 M 270 440 L 80 280 L 270 120"},
	"Leftrightarrow": {w: 820, isRel: true, path: "M 160 350 L 660 350 M 160 210 L 660 210 M 270 440 L 80 280 L 270 120 M 550 440 L 740 280 L 550 120"},
	"iff":            {w: 820, isRel: true, path: "M 160 350 L 660 350 M 160 210 L 660 210 M 270 440 L 80 280 L 270 120 M 550 440 L 740 280 L 550 120"},
	"dots":           {w: 720, path: "D 140 50 45 D 360 50 45 D 580 50 45"},
	"ldots":          {w: 720, path: "D 140 50 45 D 360 50 45 D 580 50 45"},
	"cdots":          {w: 720, path: "D 140 280 45 D 360 280 45 D 580 280 45"},
	"vdots":          {w: 320, path: "D 160 80 45 D 160 280 45 D 160 480 45"},
	"ddots":          {w: 720, path: "D 140 480 45 D 360 280 45 D 580 80 45"},
	"langle":         {w: 360, path: "M 280 720 L 90 280 L 280 -160"},
	"rangle":         {w: 360, path: "M 80 720 L 270 280 L 80 -160"},
	"sum":            {w: 720, bold: true, isLg: true, limits: true, path: "M 640 580 L 640 690 L 80 690 L 400 290 L 80 -110 L 640 -110 L 640 0"},
	"prod":           {w: 740, bold: true, isLg: true, limits: true, path: "M 80 690 L 660 690 M 190 690 L 190 -110 M 550 690 L 550 -110"},
	"int":            {w: 400, bold: true, isLg: true, path: "M 340 690 C 300 750 230 740 220 620 L 180 -60 C 170 -180 100 -190 60 -130 D 340 680 32 D 60 -120 32"},
}

var latexUprightFuncs = map[string]bool{
	"sin": true, "cos": true, "tan": true, "cot": true, "sec": true, "csc": true,
	"arcsin": true, "arccos": true, "arctan": true, "sinh": true, "cosh": true, "tanh": true,
	"log": true, "ln": true, "lg": true, "exp": true, "det": true, "dim": true,
	"ker": true, "deg": true, "gcd": true, "arg": true, "Pr": true,
	"lim": true, "max": true, "min": true, "sup": true, "inf": true,
}

type mathBox struct {
	w       float64
	ascent  float64
	descent float64
	isBreak bool
	draw    func(w *streamingPDFWriter, x, baseY float64, col pdfColor)
}

type mathCtx struct {
	writer  *streamingPDFWriter
	fontSz  float64
	display bool
	style   string // "", "bf", "rm", "it", "cal", "bb"
	depth   int
}

func (mc mathCtx) withSize(sz float64) mathCtx {
	if sz < 5.5 {
		sz = 5.5
	}
	mc.fontSz = sz
	return mc
}

func (mc mathCtx) withStyle(st string) mathCtx {
	mc.style = st
	return mc
}

type latexParser struct {
	src string
	pos int
}

func (p *latexParser) skipSpaces() {
	for p.pos < len(p.src) && unicode.IsSpace(rune(p.src[p.pos])) {
		p.pos++
	}
}

func (p *latexParser) readCommand() string {
	p.pos++ // skip '\'
	if p.pos >= len(p.src) {
		return ""
	}
	c := p.src[p.pos]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		p.pos++
		return string(c)
	}
	start := p.pos
	for p.pos < len(p.src) {
		ch := p.src[p.pos]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
			p.pos++
		} else {
			break
		}
	}
	return p.src[start:p.pos]
}

func (p *latexParser) readBracedRaw() string {
	p.skipSpaces()
	if p.pos >= len(p.src) {
		return ""
	}
	if p.src[p.pos] != '{' {
		if p.src[p.pos] == '\\' {
			return "\\" + p.readCommand()
		}
		ch := p.src[p.pos : p.pos+1]
		p.pos++
		return ch
	}
	p.pos++ // skip '{'
	start := p.pos
	depth := 1
	for p.pos < len(p.src) && depth > 0 {
		if p.src[p.pos] == '\\' && p.pos+1 < len(p.src) {
			p.pos += 2
			continue
		}
		if p.src[p.pos] == '{' {
			depth++
		} else if p.src[p.pos] == '}' {
			depth--
			if depth == 0 {
				res := p.src[start:p.pos]
				p.pos++
				return res
			}
		}
		p.pos++
	}
	return p.src[start:p.pos]
}

func (p *latexParser) readOptBracketRaw() (string, bool) {
	p.skipSpaces()
	if p.pos >= len(p.src) || p.src[p.pos] != '[' {
		return "", false
	}
	p.pos++
	start := p.pos
	depth := 1
	for p.pos < len(p.src) && depth > 0 {
		if p.src[p.pos] == '[' {
			depth++
		} else if p.src[p.pos] == ']' {
			depth--
			if depth == 0 {
				res := p.src[start:p.pos]
				p.pos++
				return res, true
			}
		}
		p.pos++
	}
	return p.src[start:p.pos], true
}

func drawVectorGlyphPath(wr *streamingPDFWriter, pathStr string, x, baseY, sz float64, bold bool, col pdfColor) {
	toks := strings.Fields(pathStr)
	if len(toks) == 0 {
		return
	}
	scale := sz / 1000.0
	lw := math.Max(0.45, sz*0.068)
	if bold {
		lw = math.Max(0.55, sz*0.082)
	}
	px := func(v float64) float64 { return x + v*scale }
	py := func(v float64) float64 { return baseY + v*scale }
	pf := func(idx int) float64 {
		v, _ := strconv.ParseFloat(toks[idx], 64)
		return v
	}

	var strokeBuf strings.Builder
	var dots [][3]float64
	hasStroke := false

	for i := 0; i < len(toks); {
		switch toks[i] {
		case "M":
			if i+2 < len(toks) {
				strokeBuf.WriteString(fmt.Sprintf("%.2f %.2f m ", px(pf(i+1)), py(pf(i+2))))
				i += 3
				continue
			}
		case "L":
			if i+2 < len(toks) {
				strokeBuf.WriteString(fmt.Sprintf("%.2f %.2f l ", px(pf(i+1)), py(pf(i+2))))
				hasStroke = true
				i += 3
				continue
			}
		case "C":
			if i+6 < len(toks) {
				strokeBuf.WriteString(fmt.Sprintf("%.2f %.2f %.2f %.2f %.2f %.2f c ",
					px(pf(i+1)), py(pf(i+2)), px(pf(i+3)), py(pf(i+4)), px(pf(i+5)), py(pf(i+6))))
				hasStroke = true
				i += 7
				continue
			}
		case "Z":
			strokeBuf.WriteString("h ")
			hasStroke = true
			i++
			continue
		case "D":
			if i+3 < len(toks) {
				dots = append(dots, [3]float64{px(pf(i + 1)), py(pf(i + 2)), pf(i+3) * scale})
				i += 4
				continue
			}
		}
		i++
	}

	if hasStroke {
		wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w 1 J 1 j %sS Q\n",
			col.r, col.g, col.b, lw, strokeBuf.String()))
	}
	for _, d := range dots {
		cx, cy, rad := d[0], d[1], math.Max(0.4, d[2])
		k := rad * 0.5523
		wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f rg %.2f %.2f m %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c f Q\n",
			col.r, col.g, col.b,
			cx+rad, cy,
			cx+rad, cy+k, cx+k, cy+rad, cx, cy+rad,
			cx-k, cy+rad, cx-rad, cy+k, cx-rad, cy,
			cx-rad, cy-k, cx-k, cy-rad, cx, cy-rad,
			cx+k, cy-rad, cx+rad, cy-k, cx+rad, cy))
	}
}

func makeVectorGlyphBox(sp vecGlyphSpec, sz float64) mathBox {
	w := (sp.w / 1000.0) * sz
	asc := sz * 0.74
	desc := sz * 0.22
	if sp.isLg {
		asc = sz * 0.76
		desc = sz * 0.24
	}
	return mathBox{
		w:       w,
		ascent:  asc,
		descent: desc,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			drawVectorGlyphPath(wr, sp.path, x, baseY, sz, sp.bold, col)
		},
	}
}

func makeTextBox(text, fontRef string, family string, bold, italic bool, sz float64) mathBox {
	w := measureTextWidth(text, family, bold, italic, nil, sz)
	return mathBox{
		w:       w,
		ascent:  sz * 0.74,
		descent: sz * 0.22,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			wr.pageStream.WriteString(fmt.Sprintf("BT /%s %.2f Tf %.3f %.3f %.3f rg %.2f %.2f Td %s Tj ET\n",
				fontRef, sz, col.r, col.g, col.b, x, baseY, pdfEscapeWinAnsi(toWinAnsiBytes(text))))
		},
	}
}

func makeSpacerBox(w float64) mathBox {
	return mathBox{w: w, draw: func(*streamingPDFWriter, float64, float64, pdfColor) {}}
}

func makeHListBox(items []mathBox) mathBox {
	var totalW, maxAsc, maxDesc float64
	for _, it := range items {
		totalW += it.w
		if it.ascent > maxAsc {
			maxAsc = it.ascent
		}
		if it.descent > maxDesc {
			maxDesc = it.descent
		}
	}
	return mathBox{
		w:       totalW,
		ascent:  maxAsc,
		descent: maxDesc,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			cx := x
			for _, it := range items {
				if it.draw != nil {
					it.draw(wr, cx, baseY, col)
				}
				cx += it.w
			}
		},
	}
}

func makeHBarBox(sz float64, style string) mathBox {
	bold := style == "bf"
	italic := style != "rm" && style != "bf"
	fRef := selectFontRef("serif", bold, italic)
	base := makeTextBox("h", fRef, "serif", bold, italic, sz)
	return mathBox{
		w:       base.w,
		ascent:  base.ascent,
		descent: base.descent,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			if base.draw != nil {
				base.draw(wr, x, baseY, col)
			}
			y1 := baseY + sz*0.50
			y2 := baseY + sz*0.60
			wr.drawLine(x+base.w*0.05, y1, x+base.w*0.62, y2, col, math.Max(0.45, sz*0.055))
		},
	}
}

func makeDoubleStruckBox(text string, sz float64) mathBox {
	fRef := selectFontRef("serif", true, false)
	base := makeTextBox(text, fRef, "serif", true, false, sz)
	return mathBox{
		w:       base.w + sz*0.08,
		ascent:  base.ascent,
		descent: base.descent,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			if base.draw != nil {
				base.draw(wr, x+sz*0.06, baseY, col)
			}
			lw := math.Max(0.45, sz*0.05)
			wr.drawLine(x+sz*0.14, baseY+0.2, x+sz*0.14, baseY+sz*0.66, col, lw)
		},
	}
}

func makeFractionBox(num, den mathBox, sz float64) mathBox {
	pad := sz * 0.14
	bw := math.Max(num.w, den.w) + pad*2
	axis := sz * 0.28
	gap := math.Max(1.6, sz*0.16)
	asc := axis + gap + num.descent + num.ascent
	desc := math.Max(0, den.ascent+den.descent+gap-axis)
	lw := math.Max(0.45, sz*0.055)
	return mathBox{
		w:       bw,
		ascent:  asc,
		descent: desc,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			nx := x + (bw-num.w)/2.0
			ny := baseY + axis + gap + num.descent
			if num.draw != nil {
				num.draw(wr, nx, ny, col)
			}
			wr.drawLine(x+pad*0.3, baseY+axis, x+bw-pad*0.3, baseY+axis, col, lw)
			dx := x + (bw-den.w)/2.0
			dy := baseY + axis - gap - den.ascent
			if den.draw != nil {
				den.draw(wr, dx, dy, col)
			}
		},
	}
}

func makeSqrtBox(index *mathBox, body mathBox, sz float64) mathBox {
	hookW := sz * 0.55
	idxExtra := 0.0
	if index != nil && index.w > hookW*0.45 {
		idxExtra = index.w - hookW*0.45
	}
	padTop := math.Max(1.8, sz*0.18)
	padRight := sz * 0.14
	totW := idxExtra + hookW + body.w + padRight
	asc := body.ascent + padTop + 0.8
	if index != nil {
		idxTop := sz*0.42 + index.ascent + index.descent
		if idxTop > asc {
			asc = idxTop
		}
	}
	desc := math.Max(body.descent, sz*0.18)
	lw := math.Max(0.5, sz*0.055)

	return mathBox{
		w:       totW,
		ascent:  asc,
		descent: desc,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			rx := x + idxExtra
			topY := baseY + body.ascent + padTop
			botY := baseY - math.Max(body.descent*0.75, sz*0.12)
			midY := baseY + sz*0.26
			wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w 1 J 1 j %.2f %.2f m %.2f %.2f l %.2f %.2f l %.2f %.2f l %.2f %.2f l S Q\n",
				col.r, col.g, col.b, lw,
				rx, midY,
				rx+hookW*0.24, midY+sz*0.06,
				rx+hookW*0.52, botY,
				rx+hookW*0.95, topY,
				rx+hookW+body.w+padRight*0.6, topY))
			if index != nil && index.draw != nil {
				index.draw(wr, x, baseY+sz*0.42+index.descent, col)
			}
			if body.draw != nil {
				body.draw(wr, rx+hookW, baseY, col)
			}
		},
	}
}

func makeDelimiterBox(delim string, topYRel, botYRel, sz float64, isLeft bool) mathBox {
	totH := topYRel + botYRel
	if totH <= sz*1.32 && delim != "\\langle" && delim != "\\rangle" {
		switch delim {
		case "(", ")", "[", "]", "|", "{", "}":
			fRef := selectFontRef("serif", false, false)
			return makeTextBox(delim, fRef, "serif", false, false, sz)
		}
	}

	lw := math.Max(0.6, sz*0.065)
	switch delim {
	case "(", ")":
		dw := math.Max(sz*0.36, math.Min(sz*0.72, totH*0.16))
		return mathBox{
			w: dw, ascent: topYRel, descent: botYRel,
			draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
				yTop := baseY + topYRel
				yBot := baseY - botYRel
				if delim == "(" {
					xEdge := x + dw*0.82
					xCtrl := x + dw*0.05
					wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f %.2f %.2f %.2f %.2f c S Q\n",
						col.r, col.g, col.b, lw, xEdge, yTop, xCtrl, yTop-totH*0.22, xCtrl, yBot+totH*0.22, xEdge, yBot))
				} else {
					xEdge := x + dw*0.18
					xCtrl := x + dw*0.95
					wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f %.2f %.2f %.2f %.2f c S Q\n",
						col.r, col.g, col.b, lw, xEdge, yTop, xCtrl, yTop-totH*0.22, xCtrl, yBot+totH*0.22, xEdge, yBot))
				}
			},
		}
	case "[", "]":
		dw := sz * 0.36
		return mathBox{
			w: dw, ascent: topYRel, descent: botYRel,
			draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
				yTop := baseY + topYRel
				yBot := baseY - botYRel
				if delim == "[" {
					x0, x1 := x+dw*0.85, x+dw*0.28
					wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l %.2f %.2f l %.2f %.2f l S Q\n",
						col.r, col.g, col.b, lw, x0, yTop, x1, yTop, x1, yBot, x0, yBot))
				} else {
					x0, x1 := x+dw*0.15, x+dw*0.72
					wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l %.2f %.2f l %.2f %.2f l S Q\n",
						col.r, col.g, col.b, lw, x0, yTop, x1, yTop, x1, yBot, x0, yBot))
				}
			},
		}
	case "{", "}":
		dw := math.Max(sz*0.44, math.Min(sz*0.75, totH*0.16))
		return mathBox{
			w: dw, ascent: topYRel, descent: botYRel,
			draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
				yTop := baseY + topYRel
				yBot := baseY - botYRel
				yMid := (yTop + yBot) / 2.0
				if delim == "{" {
					xOut, xStem, xTip := x+dw*0.85, x+dw*0.45, x+dw*0.12
					wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c S Q\n",
						col.r, col.g, col.b, lw,
						xOut, yTop, xStem, yTop, xStem, yMid+totH*0.12, xTip, yMid,
						xStem, yMid-totH*0.12, xStem, yBot, xOut, yBot))
				} else {
					xOut, xStem, xTip := x+dw*0.15, x+dw*0.55, x+dw*0.88
					wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c S Q\n",
						col.r, col.g, col.b, lw,
						xOut, yTop, xStem, yTop, xStem, yMid+totH*0.12, xTip, yMid,
						xStem, yMid-totH*0.12, xStem, yBot, xOut, yBot))
				}
			},
		}
	case "|":
		dw := sz * 0.28
		return mathBox{
			w: dw, ascent: topYRel, descent: botYRel,
			draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
				wr.drawLine(x+dw*0.5, baseY-botYRel, x+dw*0.5, baseY+topYRel, col, lw)
			},
		}
	case "\\|", "‖":
		dw := sz * 0.42
		return mathBox{
			w: dw, ascent: topYRel, descent: botYRel,
			draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
				wr.drawLine(x+dw*0.33, baseY-botYRel, x+dw*0.33, baseY+topYRel, col, lw)
				wr.drawLine(x+dw*0.67, baseY-botYRel, x+dw*0.67, baseY+topYRel, col, lw)
			},
		}
	case "\\langle", "\\rangle":
		dw := math.Max(sz*0.38, math.Min(sz*0.65, totH*0.18))
		return mathBox{
			w: dw, ascent: topYRel, descent: botYRel,
			draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
				yTop := baseY + topYRel
				yBot := baseY - botYRel
				yMid := (yTop + yBot) / 2.0
				if delim == "\\langle" {
					wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l %.2f %.2f l S Q\n",
						col.r, col.g, col.b, lw, x+dw*0.85, yTop, x+dw*0.20, yMid, x+dw*0.85, yBot))
				} else {
					wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l %.2f %.2f l S Q\n",
						col.r, col.g, col.b, lw, x+dw*0.15, yTop, x+dw*0.80, yMid, x+dw*0.15, yBot))
				}
			},
		}
	default:
		_ = isLeft
		return makeSpacerBox(0)
	}
}

func wrapStretchyDelimiters(leftDelim string, inner mathBox, rightDelim string, sz float64) mathBox {
	top := math.Max(inner.ascent+1.5, sz*0.78)
	bot := math.Max(inner.descent+1.5, sz*0.24)
	lb := makeDelimiterBox(leftDelim, top, bot, sz, true)
	rb := makeDelimiterBox(rightDelim, top, bot, sz, false)
	return makeHListBox([]mathBox{lb, inner, rb})
}

func makeAccentBox(kind string, base mathBox, sz float64) mathBox {
	accH := sz * 0.24
	if kind == "vec" {
		accH = sz * 0.28
	}
	lw := math.Max(0.45, sz*0.05)
	return mathBox{
		w:       base.w,
		ascent:  base.ascent + accH + 1.0,
		descent: base.descent,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			if base.draw != nil {
				base.draw(wr, x, baseY, col)
			}
			y := baseY + base.ascent + 1.5
			cx := x + base.w/2.0
			switch kind {
			case "hat", "widehat":
				hw := math.Min(base.w*0.42, sz*0.32)
				wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l %.2f %.2f l S Q\n",
					col.r, col.g, col.b, lw, cx-hw, y, cx, y+accH*0.8, cx+hw, y))
			case "bar", "overline":
				pad := math.Min(base.w*0.08, 1.5)
				wr.drawLine(x+pad, y+0.6, x+base.w-pad, y+0.6, col, lw)
			case "vec":
				x0 := x + base.w*0.1
				x1 := x + base.w*0.9
				yv := y + accH*0.45
				wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f l %.2f %.2f m %.2f %.2f l %.2f %.2f l S Q\n",
					col.r, col.g, col.b, lw, x0, yv, x1, yv, x1-sz*0.14, yv+sz*0.09, x1, yv, x1-sz*0.14, yv-sz*0.09))
			case "tilde", "widetilde":
				hw := math.Min(base.w*0.42, sz*0.32)
				wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f %.2f %.2f %.2f %.2f c S Q\n",
					col.r, col.g, col.b, lw, cx-hw, y, cx-hw*0.3, y+accH*1.1, cx+hw*0.3, y-accH*0.4, cx+hw, y+accH*0.5))
			case "dot":
				wr.drawRect(cx-lw*0.7, y, lw*1.4, lw*1.4, col, pdfColor{}, 0)
			case "ddot":
				d := sz * 0.12
				wr.drawRect(cx-d-lw*0.6, y, lw*1.3, lw*1.3, col, pdfColor{}, 0)
				wr.drawRect(cx+d-lw*0.6, y, lw*1.3, lw*1.3, col, pdfColor{}, 0)
			}
		},
	}
}

func makeMatrixBox(env string, bodyRaw string, mc mathCtx) mathBox {
	rowStrs := strings.Split(bodyRaw, `\\`)
	var grid [][]mathBox
	maxCols := 0
	for _, rStr := range rowStrs {
		if strings.TrimSpace(rStr) == "" && len(rowStrs) > 1 {
			continue
		}
		colStrs := strings.Split(rStr, "&")
		row := make([]mathBox, len(colStrs))
		for c, cStr := range colStrs {
			row[c] = parseMathExpr(strings.TrimSpace(cStr), mc)
		}
		if len(row) > maxCols {
			maxCols = len(row)
		}
		grid = append(grid, row)
	}
	if len(grid) == 0 || maxCols == 0 {
		return makeSpacerBox(0)
	}

	colW := make([]float64, maxCols)
	rowAsc := make([]float64, len(grid))
	rowDesc := make([]float64, len(grid))
	for r, row := range grid {
		rowAsc[r] = mc.fontSz * 0.65
		rowDesc[r] = mc.fontSz * 0.25
		for c, cell := range row {
			if cell.w > colW[c] {
				colW[c] = cell.w
			}
			if cell.ascent > rowAsc[r] {
				rowAsc[r] = cell.ascent
			}
			if cell.descent > rowDesc[r] {
				rowDesc[r] = cell.descent
			}
		}
	}

	colGap := mc.fontSz * 0.65
	rowGap := mc.fontSz * 0.35
	innerW := 0.0
	for c, cw := range colW {
		innerW += cw
		if c < maxCols-1 {
			innerW += colGap
		}
	}
	totH := 0.0
	for r := range grid {
		totH += rowAsc[r] + rowDesc[r]
		if r < len(grid)-1 {
			totH += rowGap
		}
	}

	axis := mc.fontSz * 0.28
	topRel := totH/2.0 + axis
	botRel := totH/2.0 - axis

	innerBox := mathBox{
		w:       innerW,
		ascent:  topRel,
		descent: botRel,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			curTop := baseY + topRel
			for r, row := range grid {
				rowBase := curTop - rowAsc[r]
				cx := x
				for c := 0; c < len(row); c++ {
					cell := row[c]
					dx := cx + (colW[c]-cell.w)/2.0
					if env == "cases" || env == "aligned" {
						dx = cx
					}
					if cell.draw != nil {
						cell.draw(wr, dx, rowBase, col)
					}
					cx += colW[c] + colGap
				}
				curTop -= rowAsc[r] + rowDesc[r] + rowGap
			}
		},
	}

	var lDel, rDel string
	switch env {
	case "pmatrix":
		lDel, rDel = "(", ")"
	case "bmatrix":
		lDel, rDel = "[", "]"
	case "vmatrix":
		lDel, rDel = "|", "|"
	case "Bmatrix":
		lDel, rDel = "{", "}"
	case "Vmatrix":
		lDel, rDel = "\\|", "\\|"
	case "cases":
		lDel, rDel = "{", ""
	}
	if lDel == "" && rDel == "" {
		return innerBox
	}
	return wrapStretchyDelimiters(lDel, innerBox, rDel, mc.fontSz)
}

func makeIntegralBox(count int, hasCircle bool, sz float64, display bool) mathBox {
	scale := 1.18
	if display {
		scale = 1.48
	}
	intSz := sz * scale
	sp := latexVecGlyphs["int"]
	singleW := (sp.w / 1000.0) * intSz
	step := singleW * 0.68
	totW := singleW + float64(count-1)*step
	asc := intSz * 0.76
	desc := intSz * 0.24
	return mathBox{
		w:       totW,
		ascent:  asc,
		descent: desc,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			for i := 0; i < count; i++ {
				ix := x + float64(i)*step
				drawVectorGlyphPath(wr, sp.path, ix, baseY, intSz, sp.bold, col)
			}
			if hasCircle {
				cx := x + totW*0.50
				cy := baseY + intSz*0.28
				rad := sz * 0.22
				k := rad * 0.5523
				lw := math.Max(0.45, sz*0.055)
				wr.pageStream.WriteString(fmt.Sprintf("q %.3f %.3f %.3f RG %.2f w %.2f %.2f m %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c %.2f %.2f %.2f %.2f %.2f %.2f c S Q\n",
					col.r, col.g, col.b, lw,
					cx+rad, cy,
					cx+rad, cy+k, cx+k, cy+rad, cx, cy+rad,
					cx-k, cy+rad, cx-rad, cy+k, cx-rad, cy,
					cx-rad, cy-k, cx-k, cy-rad, cx, cy-rad,
					cx+k, cy-rad, cx+rad, cy-k, cx+rad, cy))
			}
		},
	}
}

func attachScripts(base mathBox, sup, sub *mathBox, centerLimits bool, sz float64) mathBox {
	if sup == nil && sub == nil {
		return base
	}
	if centerLimits {
		maxW := base.w
		if sup != nil && sup.w > maxW {
			maxW = sup.w
		}
		if sub != nil && sub.w > maxW {
			maxW = sub.w
		}
		gap := sz * 0.12
		asc := base.ascent
		desc := base.descent
		if sup != nil {
			asc += gap + sup.ascent + sup.descent
		}
		if sub != nil {
			desc += gap + sub.ascent + sub.descent
		}
		return mathBox{
			w:       maxW,
			ascent:  asc,
			descent: desc,
			draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
				if base.draw != nil {
					base.draw(wr, x+(maxW-base.w)/2.0, baseY, col)
				}
				if sup != nil && sup.draw != nil {
					sy := baseY + base.ascent + gap + sup.descent
					sup.draw(wr, x+(maxW-sup.w)/2.0, sy, col)
				}
				if sub != nil && sub.draw != nil {
					sy := baseY - base.descent - gap - sub.ascent
					sub.draw(wr, x+(maxW-sub.w)/2.0, sy, col)
				}
			},
		}
	}

	scriptW := 0.0
	if sup != nil && sup.w > scriptW {
		scriptW = sup.w
	}
	if sub != nil && sub.w > scriptW {
		scriptW = sub.w
	}
	supBaseOffset := math.Max(base.ascent*0.56, sz*0.38)
	subBaseOffset := math.Max(base.descent*0.65, sz*0.24)
	asc := base.ascent
	desc := base.descent
	if sup != nil {
		if t := supBaseOffset + sup.ascent; t > asc {
			asc = t
		}
	}
	if sub != nil {
		if d := subBaseOffset + sub.descent; d > desc {
			desc = d
		}
	}
	return mathBox{
		w:       base.w + scriptW + sz*0.06,
		ascent:  asc,
		descent: desc,
		draw: func(wr *streamingPDFWriter, x, baseY float64, col pdfColor) {
			if base.draw != nil {
				base.draw(wr, x, baseY, col)
			}
			sx := x + base.w + sz*0.03
			if sup != nil && sup.draw != nil {
				sup.draw(wr, sx, baseY+supBaseOffset, col)
			}
			if sub != nil && sub.draw != nil {
				sub.draw(wr, sx, baseY-subBaseOffset, col)
			}
		},
	}
}

func parseMathExpr(src string, mc mathCtx) mathBox {
	items := parseMathItems(src, mc)
	return makeHListBox(items)
}

func parseMathItems(src string, mc mathCtx) []mathBox {
	if mc.depth > 24 {
		return []mathBox{makeTextBox(src, selectFontRef("serif", false, false), "serif", false, false, mc.fontSz)}
	}
	mc.depth++
	p := &latexParser{src: src}
	var items []mathBox

	parseAtom := func() (box mathBox, canCenterLimits bool, isBreak bool, ok bool) {
		p.skipSpaces()
		if p.pos >= len(p.src) {
			return mathBox{}, false, false, false
		}
		ch := p.src[p.pos]
		if ch == '{' {
			inner := p.readBracedRaw()
			return parseMathExpr(inner, mc), false, false, true
		}
		if ch == '\\' {
			cmd := p.readCommand()
			switch cmd {
			case ",", "thinspace":
				return makeSpacerBox(mc.fontSz * 0.16), false, false, true
			case ":", ";":
				return makeSpacerBox(mc.fontSz * 0.25), false, false, true
			case "quad":
				return makeSpacerBox(mc.fontSz * 0.90), false, false, true
			case "qquad":
				return makeSpacerBox(mc.fontSz * 1.80), false, false, true
			case "!":
				return makeSpacerBox(-mc.fontSz * 0.12), false, false, true
			case " ":
				return makeSpacerBox(mc.fontSz * 0.28), false, false, true
			case "{", "}":
				return makeTextBox(cmd, selectFontRef("serif", false, false), "serif", false, false, mc.fontSz), false, false, true
			case "|":
				return makeDelimiterBox("\\|", mc.fontSz*0.75, mc.fontSz*0.24, mc.fontSz, true), false, false, true
			case "hbar":
				return makeHBarBox(mc.fontSz, mc.style), false, false, true
			case "Alpha", "Beta", "Epsilon", "Zeta", "Eta", "Iota", "Kappa", "Mu", "Nu", "Omicron", "Rho", "Tau", "Chi":
				latinMap := map[string]string{
					"Alpha": "A", "Beta": "B", "Epsilon": "E", "Zeta": "Z", "Eta": "H",
					"Iota": "I", "Kappa": "K", "Mu": "M", "Nu": "N", "Omicron": "O",
					"Rho": "R", "Tau": "T", "Chi": "X",
				}
				return makeTextBox(latinMap[cmd], selectFontRef("serif", false, false), "serif", false, false, mc.fontSz), false, false, true
			case "omicron":
				return makeTextBox("o", selectFontRef("serif", false, true), "serif", false, true, mc.fontSz), false, false, true
			case "frac", "dfrac", "tfrac":
				numRaw := p.readBracedRaw()
				denRaw := p.readBracedRaw()
				subSz := mc.fontSz * 0.80
				if !mc.display && cmd != "dfrac" {
					subSz = mc.fontSz * 0.72
				}
				subMc := mc.withSize(subSz)
				return makeFractionBox(parseMathExpr(numRaw, subMc), parseMathExpr(denRaw, subMc), mc.fontSz), false, false, true
			case "sqrt":
				var idxBox *mathBox
				if idxRaw, hasOpt := p.readOptBracketRaw(); hasOpt {
					b := parseMathExpr(idxRaw, mc.withSize(mc.fontSz*0.56))
					idxBox = &b
				}
				bodyRaw := p.readBracedRaw()
				return makeSqrtBox(idxBox, parseMathExpr(bodyRaw, mc), mc.fontSz), false, false, true
			case "mathbf", "boldsymbol", "bm":
				arg := p.readBracedRaw()
				return parseMathExpr(arg, mc.withStyle("bf")), false, false, true
			case "mathrm", "operatorname":
				arg := p.readBracedRaw()
				return parseMathExpr(arg, mc.withStyle("rm")), false, false, true
			case "mathit":
				arg := p.readBracedRaw()
				return parseMathExpr(arg, mc.withStyle("it")), false, false, true
			case "mathcal":
				arg := p.readBracedRaw()
				return parseMathExpr(arg, mc.withStyle("cal")), false, false, true
			case "mathbb":
				arg := p.readBracedRaw()
				return parseMathExpr(arg, mc.withStyle("bb")), false, false, true
			case "text", "mbox", "textrm":
				arg := p.readBracedRaw()
				fRef := selectFontRef("sans", false, false)
				return makeTextBox(arg, fRef, "sans", false, false, mc.fontSz), false, false, true
			case "textbf":
				arg := p.readBracedRaw()
				fRef := selectFontRef("sans", true, false)
				return makeTextBox(arg, fRef, "sans", true, false, mc.fontSz), false, false, true
			case "textit":
				arg := p.readBracedRaw()
				fRef := selectFontRef("sans", false, true)
				return makeTextBox(arg, fRef, "sans", false, true, mc.fontSz), false, false, true
			case "hat", "widehat", "bar", "overline", "vec", "tilde", "widetilde", "dot", "ddot":
				arg := p.readBracedRaw()
				return makeAccentBox(cmd, parseMathExpr(arg, mc), mc.fontSz), false, false, true
			case "left":
				p.skipSpaces()
				lDel := "."
				if p.pos < len(p.src) {
					if p.src[p.pos] == '\\' {
						lDel = "\\" + p.readCommand()
					} else {
						lDel = p.src[p.pos : p.pos+1]
						p.pos++
					}
				}
				if lDel == "." {
					lDel = ""
				}
				start := p.pos
				depth := 1
				rDel := ""
				for p.pos < len(p.src) {
					if p.src[p.pos] == '\\' {
						saved := p.pos
						subCmd := p.readCommand()
						if subCmd == "left" {
							depth++
						} else if subCmd == "right" {
							depth--
							if depth == 0 {
								innerRaw := p.src[start:saved]
								p.skipSpaces()
								if p.pos < len(p.src) {
									if p.src[p.pos] == '\\' {
										rDel = "\\" + p.readCommand()
									} else {
										rDel = p.src[p.pos : p.pos+1]
										p.pos++
									}
								}
								if rDel == "." {
									rDel = ""
								}
								inner := parseMathExpr(innerRaw, mc)
								return wrapStretchyDelimiters(lDel, inner, rDel, mc.fontSz), false, false, true
							}
						}
						continue
					}
					p.pos++
				}
				return parseMathExpr(p.src[start:], mc), false, false, true
			case "begin":
				env := strings.TrimSpace(p.readBracedRaw())
				endTag := `\end{` + env + `}`
				rest := p.src[p.pos:]
				if idx := strings.Index(rest, endTag); idx != -1 {
					bodyRaw := rest[:idx]
					p.pos += idx + len(endTag)
					return makeMatrixBox(env, bodyRaw, mc), false, false, true
				}
				return makeTextBox(env, selectFontRef("serif", false, false), "serif", false, false, mc.fontSz), false, false, true
			case "iint":
				return makeIntegralBox(2, false, mc.fontSz, mc.display), false, false, true
			case "iiint":
				return makeIntegralBox(3, false, mc.fontSz, mc.display), false, false, true
			case "oint":
				return makeIntegralBox(1, true, mc.fontSz, mc.display), false, false, true
			case "int":
				return makeIntegralBox(1, false, mc.fontSz, mc.display), false, false, true
			}

			if sp, okVec := latexVecGlyphs[cmd]; okVec {
				sz := mc.fontSz
				if sp.isLg && mc.display {
					sz = mc.fontSz * 1.48
				} else if sp.isLg {
					sz = mc.fontSz * 1.15
				}
				sb := makeVectorGlyphBox(sp, sz)
				if sp.isOp || sp.isRel {
					pad := mc.fontSz * 0.14
					if sp.isRel {
						pad = mc.fontSz * 0.22
					}
					return makeHListBox([]mathBox{makeSpacerBox(pad), sb, makeSpacerBox(pad)}), false, sp.isRel, true
				}
				return sb, sp.limits && mc.display, false, true
			}

			if latexUprightFuncs[cmd] {
				fRef := selectFontRef("serif", false, false)
				b := makeTextBox(cmd, fRef, "serif", false, false, mc.fontSz)
				pad := mc.fontSz * 0.14
				lim := mc.display && (cmd == "lim" || cmd == "max" || cmd == "min" || cmd == "sup" || cmd == "inf")
				return makeHListBox([]mathBox{b, makeSpacerBox(pad)}), lim, false, true
			}

			fRef := selectFontRef("serif", false, false)
			return makeTextBox(cmd, fRef, "serif", false, false, mc.fontSz), false, false, true
		}

		p.pos++
		s := string(ch)
		switch ch {
		case '+', '-':
			if len(items) == 0 {
				return makeTextBox(s, selectFontRef("serif", false, false), "serif", false, false, mc.fontSz), false, false, true
			}
			pad := mc.fontSz * 0.18
			b := makeTextBox(s, selectFontRef("serif", false, false), "serif", false, false, mc.fontSz)
			return makeHListBox([]mathBox{makeSpacerBox(pad), b, makeSpacerBox(pad)}), false, true, true
		case '=', '<', '>':
			pad := mc.fontSz * 0.22
			b := makeTextBox(s, selectFontRef("serif", false, false), "serif", false, false, mc.fontSz)
			return makeHListBox([]mathBox{makeSpacerBox(pad), b, makeSpacerBox(pad)}), false, true, true
		case ',', ';':
			b := makeTextBox(s, selectFontRef("serif", false, false), "serif", false, false, mc.fontSz)
			return makeHListBox([]mathBox{b, makeSpacerBox(mc.fontSz * 0.14)}), false, false, true
		case '(', ')', '[', ']', '|', '/', '.', ':', '!':
			return makeTextBox(s, selectFontRef("serif", false, false), "serif", false, false, mc.fontSz), false, false, true
		default:
			if ch >= '0' && ch <= '9' {
				bold := mc.style == "bf"
				return makeTextBox(s, selectFontRef("serif", bold, false), "serif", bold, false, mc.fontSz), false, false, true
			}
			if mc.style == "bb" {
				return makeDoubleStruckBox(s, mc.fontSz), false, false, true
			}
			bold := mc.style == "bf" || mc.style == "cal"
			italic := mc.style != "rm" && mc.style != "bf"
			if mc.style == "cal" {
				italic = true
			}
			return makeTextBox(s, selectFontRef("serif", bold, italic), "serif", bold, italic, mc.fontSz), false, false, true
		}
	}

	for {
		base, centerLim, isBreak, ok := parseAtom()
		if !ok {
			break
		}
		var supBox, subBox *mathBox
		for {
			p.skipSpaces()
			if p.pos >= len(p.src) {
				break
			}
			if p.src[p.pos] == '^' && supBox == nil {
				p.pos++
				arg := p.readBracedRaw()
				b := parseMathExpr(arg, mc.withSize(mc.fontSz*0.70))
				supBox = &b
			} else if p.src[p.pos] == '_' && subBox == nil {
				p.pos++
				arg := p.readBracedRaw()
				b := parseMathExpr(arg, mc.withSize(mc.fontSz*0.70))
				subBox = &b
			} else {
				break
			}
		}
		outBox := attachScripts(base, supBox, subBox, centerLim, mc.fontSz)
		outBox.isBreak = isBreak
		items = append(items, outBox)
	}
	return items
}

func layoutInlineMath(expr string, fontSz float64) *mathBox {
	b := parseMathExpr(strings.TrimSpace(expr), mathCtx{fontSz: fontSz, display: false})
	return &b
}

func (w *streamingPDFWriter) renderDisplayMath(expr string, cw float64) {
	st := w.style.body
	sz := math.Max(11.0, st.fontSize*1.08)
	items := parseMathItems(strings.TrimSpace(expr), mathCtx{writer: w, fontSz: sz, display: true})
	if len(items) == 0 {
		return
	}

	var lines [][]mathBox
	var cur []mathBox
	curW := 0.0
	for _, it := range items {
		if curW+it.w > cw && len(cur) > 0 {
			splitAt := -1
			for k := len(cur) - 1; k >= 1; k-- {
				if cur[k].isBreak {
					splitAt = k
					break
				}
			}
			if splitAt > 0 {
				lines = append(lines, cur[:splitAt])
				rem := append([]mathBox(nil), cur[splitAt:]...)
				cur = append(rem, it)
				curW = 0
				for _, r := range cur {
					curW += r.w
				}
				continue
			}
		}
		cur = append(cur, it)
		curW += it.w
	}
	if len(cur) > 0 {
		lines = append(lines, cur)
	}

	w.curY -= 4
	for _, ln := range lines {
		box := makeHListBox(ln)
		scale := 1.0
		if box.w > cw && box.w > 1 {
			scale = cw / box.w
		}
		drawW := box.w * scale
		asc := box.ascent * scale
		desc := box.descent * scale
		neededH := asc + desc + 4
		w.ensureSpace(neededH)
		baseY := w.curY - asc - 2
		startX := w.style.marginLeft + (cw-drawW)/2.0
		if scale < 0.999 {
			w.pageStream.WriteString(fmt.Sprintf("q %.4f 0 0 %.4f %.2f %.2f cm\n", scale, scale, startX, baseY))
			if box.draw != nil {
				box.draw(w, 0, 0, st.color)
			}
			w.pageStream.WriteString("Q\n")
		} else if box.draw != nil {
			box.draw(w, startX, baseY, st.color)
		}
		w.curY -= neededH + 4
	}
	w.curY -= 4
}
