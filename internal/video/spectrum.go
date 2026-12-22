//go:build !386

package video

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
	"time"

	"github.com/go-fft/fft"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const (
	spectrumSize   = 1024
	spectrumHop    = spectrumSize / 2
	spectrumBins   = spectrumSize/2 + 1
	waterfallWidth = 1024
	waterfallFloor = -90
)

var waterfallPlot = image.Rect(40, 16, 40+waterfallWidth, 16+spectrumBins)

// Overlapping Hann windows produce one FFT per hop. Long tracks combine
// adjacent time columns using peak power, keeping short events and bounding RAM.
type audioWaterfall struct {
	plan             *fft.RealPlan
	window           [spectrumSize]float64
	input            [spectrumSize]float64
	windowed         [spectrumSize]float64
	bins             [spectrumBins]complex128
	columns          [][spectrumBins]float32
	used             int
	samples          int
	windows          int
	windowsPerColumn int
}

func newAudioWaterfall() *audioWaterfall {
	w := &audioWaterfall{
		plan:             fft.NewRealPlan(spectrumSize),
		columns:          make([][spectrumBins]float32, 0, waterfallWidth),
		used:             spectrumHop,
		windowsPerColumn: 1,
	}
	for i := range w.window {
		w.window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/spectrumSize)
	}
	return w
}

func (w *audioWaterfall) add(sample int16) {
	w.input[w.used] = float64(sample) / 32768
	w.used++
	w.samples++
	if w.used == spectrumSize {
		w.accumulate()
	}
}

func (w *audioWaterfall) accumulate() {
	clear(w.input[w.used:])
	for i, sample := range w.input {
		w.windowed[i] = sample * w.window[i]
	}
	w.plan.RFFT(w.bins[:], w.windowed[:])

	if w.windows/w.windowsPerColumn == waterfallWidth {
		for i := range waterfallWidth / 2 {
			for bin := range spectrumBins {
				w.columns[i][bin] = max(w.columns[2*i][bin], w.columns[2*i+1][bin])
			}
		}
		w.columns = w.columns[:waterfallWidth/2]
		w.windowsPerColumn *= 2
	}
	column := w.windows / w.windowsPerColumn
	if column == len(w.columns) {
		w.columns = append(w.columns, [spectrumBins]float32{})
	}
	for i, bin := range w.bins {
		// Correct the Hann window's gain and combine the two sides of real tones.
		scale := 4.0 / spectrumSize
		if i == 0 || i == len(w.bins)-1 {
			scale /= 2
		}
		power := float32((real(bin)*real(bin) + imag(bin)*imag(bin)) * scale * scale)
		w.columns[column][i] = max(w.columns[column][i], power)
	}

	copy(w.input[:spectrumHop], w.input[spectrumHop:])
	w.used = spectrumHop
	w.windows++
}

func (w *audioWaterfall) image() image.Image {
	if w.used > spectrumHop {
		w.accumulate()
	}
	plot := waterfallPlot
	img := image.NewRGBA(image.Rect(0, 0, plot.Max.X+72, plot.Max.Y+34))
	background := image.NewUniform(color.RGBA{17, 24, 36, 255})
	axis := image.NewUniform(color.RGBA{211, 222, 233, 255})
	draw.Draw(img, img.Bounds(), background, image.Point{}, draw.Src)

	colors := make([]color.RGBA, 1+plot.Dy())
	for i := range colors {
		colors[i] = waterfallColor(float64(i) / float64(plot.Dy()))
	}
	for x := 0; w.samples > 0 && x < plot.Dx(); x++ {
		sample := int(int64(x) * int64(w.samples) / int64(plot.Dx()))
		column := &w.columns[sample/(spectrumHop*w.windowsPerColumn)]
		for bin, power := range column {
			db := max(waterfallFloor, min(0, 10*math.Log10(float64(power))))
			level := int((1-db/waterfallFloor)*float64(plot.Dy()) + 0.5)
			img.SetRGBA(plot.Min.X+x, plot.Max.Y-1-bin, colors[level])
		}
	}

	text := font.Drawer{Dst: img, Src: axis, Face: basicfont.Face7x13}
	for khz := 0; khz <= audioRate/2000; khz++ {
		y := plot.Max.Y - 1 - khz*2000*(plot.Dy()-1)/audioRate
		draw.Draw(img, image.Rect(plot.Min.X-4, y, plot.Min.X, y+1), axis, image.Point{}, draw.Src)
		text.Dot = fixed.P(22, y+4)
		text.DrawString(strconv.Itoa(khz))
	}
	text.Dot = fixed.P(15, 11)
	text.DrawString("kHz")

	const timeTicks = 5
	duration := time.Duration(w.samples) * time.Second / audioRate
	for tick := 0; tick <= timeTicks; tick++ {
		x := plot.Min.X + tick*(plot.Dx()-1)/timeTicks
		draw.Draw(img, image.Rect(x, plot.Max.Y, x+1, plot.Max.Y+4), axis, image.Point{}, draw.Src)
		text.Dot = fixed.P(x-31, plot.Max.Y+18)
		text.DrawString(Timestamp(duration * time.Duration(tick) / timeTicks))
	}

	keyX := plot.Max.X + 10
	for y := range plot.Dy() {
		shade := colors[plot.Dy()-1-y]
		for x := keyX; x < keyX+12; x++ {
			img.SetRGBA(x, plot.Min.Y+y, shade)
		}
	}
	for db := 0; db >= waterfallFloor; db -= 15 {
		y := plot.Min.Y + db*(plot.Dy()-1)/waterfallFloor
		text.Dot = fixed.P(keyX+18, y+4)
		text.DrawString(strconv.Itoa(db))
	}
	text.Dot = fixed.P(keyX, 11)
	text.DrawString("dBFS")
	return img
}

func waterfallColor(level float64) color.RGBA {
	stops := [...]color.RGBA{
		{9, 15, 32, 255},
		{28, 53, 112, 255},
		{10, 151, 156, 255},
		{251, 179, 65, 255},
		{255, 247, 197, 255},
	}
	position := level * float64(len(stops)-1)
	i := min(int(position), len(stops)-2)
	from, to := stops[i], stops[i+1]
	mix := position - float64(i)
	return color.RGBA{
		R: uint8(float64(from.R)*(1-mix) + float64(to.R)*mix),
		G: uint8(float64(from.G)*(1-mix) + float64(to.G)*mix),
		B: uint8(float64(from.B)*(1-mix) + float64(to.B)*mix),
		A: 255,
	}
}
