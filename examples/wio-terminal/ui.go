package main

import (
	"image/color"
	"math"

	"tinygo.org/x/tinyfont"
	"tinygo.org/x/tinyfont/freesans"
)

// canvas is what the drawing needs of the display; *ili9341.Device satisfies it. The last
// three methods are what tinyfont draws text with.
type canvas interface {
	FillScreen(c color.RGBA)
	FillRectangle(x, y, w, h int16, c color.RGBA) error
	Size() (x, y int16)
	SetPixel(x, y int16, c color.RGBA)
	Display() error
}

// A dark background with one accent color per state.
var (
	dark   = color.RGBA{0x12, 0x16, 0x1C, 255}
	track  = color.RGBA{0x2A, 0x31, 0x3B, 255}
	light  = color.RGBA{0xD0, 0xD6, 0xDE, 255}
	dim    = color.RGBA{0x7B, 0x87, 0x94, 255}
	cyan   = color.RGBA{0x2D, 0xD4, 0xBF, 255}
	orange = color.RGBA{0xF5, 0x9E, 0x0B, 255}
	green  = color.RGBA{0x34, 0xD3, 0x99, 255}
	red    = color.RGBA{0xF8, 0x71, 0x71, 255}
)

// ui draws the screens. A file stands for the volume; the padlock on it says what writing
// may do: closed is read mode (writes are protected), open is write mode.
type ui struct{ c canvas }

// clear starts a screen: a dark background and, at the top, the name of what the screen is about.
func (u ui) clear() {
	const name = "QSPIFLASH VOLUME"
	u.c.FillScreen(dark)
	_, w := tinyfont.LineWidth(&freesans.Bold12pt7b, name)
	tinyfont.WriteLine(u.c, &freesans.Bold12pt7b, (320-int16(w))/2, 30, name, dim)
}

// ring fills a circle, or the band between radii ri and ro (ri = 0 for a disc), one row at a
// time. The squares carry a half-pixel more (+ro, +ri), so the top and the sides are flat
// instead of ending in a one-pixel spike.
func (u ui) ring(cx, cy, ro, ri int16, col color.RGBA) {
	for dy := -ro; dy <= ro; dy++ {
		xo := int16(math.Sqrt(float64(ro*ro + ro - dy*dy)))
		hole := ri*ri + ri - dy*dy
		if hole <= 0 {
			u.c.FillRectangle(cx-xo, cy+dy, 2*xo+1, 1, col)
			continue
		}
		xi := int16(math.Sqrt(float64(hole)))
		u.c.FillRectangle(cx-xo, cy+dy, xo-xi, 1, col)
		u.c.FillRectangle(cx+xi+1, cy+dy, xo-xi, 1, col)
	}
}

func (u ui) roundRect(x, y, w, h, r int16, col color.RGBA) {
	u.c.FillRectangle(x+r, y, w-2*r, h, col)
	u.c.FillRectangle(x, y+r, w, h-2*r, col)
	for _, p := range [4][2]int16{{x + r, y + r}, {x + w - r - 1, y + r}, {x + r, y + h - r - 1}, {x + w - r - 1, y + h - r - 1}} {
		u.ring(p[0], p[1], r, 0, col)
	}
}

// line draws a thick straight line as a row of small squares.
func (u ui) line(x0, y0, x1, y1, t int16, col color.RGBA) {
	n := max(abs(x1-x0), abs(y1-y0), 1)
	for i := int16(0); i <= n; i++ {
		u.c.FillRectangle(x0+(x1-x0)*i/n-t/2, y0+(y1-y0)*i/n-t/2, t, t, col)
	}
}

func abs(v int16) int16 {
	if v < 0 {
		return -v
	}
	return v
}

// padlock draws a lock whose body is centered on (cx, cy), at k percent of its full size (88 px
// wide). bg is the color behind it: the keyhole and the lifted shackle leg are cut out in it.
func (u ui) padlock(cx, cy, k int16, open bool, col, bg color.RGBA) {
	d := func(v int16) int16 { return v * k / 100 }
	top := cy - d(34) // top of the body
	if open {
		u.ring(cx+d(14), top-d(18), d(30), d(18), col)           // the shackle, swung up and to the right
		u.c.FillRectangle(cx-d(17), top-d(17), d(27), d(17), bg) // its left leg is lifted off the body
	} else {
		u.ring(cx, top, d(30), d(18), col)
	}
	u.roundRect(cx-d(44), top, d(88), d(68), d(12), col)
	u.ring(cx, cy, d(8), 0, bg) // the keyhole
	u.c.FillRectangle(cx-d(3), cy, d(6), d(20), bg)
}

// badge draws a circle holding a check mark (ok) or a cross.
func (u ui) badge(cx, cy, r int16, ok bool, col color.RGBA) {
	u.ring(cx, cy, r, r-r/6, col)
	t, a := r/6+2, r*2/5
	if ok {
		u.line(cx-a, cy+a/6, cx-a/3, cy+a*7/6, t, col)
		u.line(cx-a/3, cy+a*7/6, cx+a*6/5, cy-a*3/4, t, col)
		return
	}
	u.line(cx-a, cy-a, cx+a, cy+a, t, col)
	u.line(cx+a, cy-a, cx-a, cy+a, t, col)
}

// bar draws a thin progress bar of done out of total.
func (u ui) bar(done, total uint32) {
	const x, y, w, h = 40, 204, 240, 12
	const r = h/2 - 1 // a corner circle of radius h/2 would spill one row over the bar
	u.roundRect(x, y, w, h, r, track)
	if fw := int16(uint64(w) * uint64(done) / uint64(total)); fw >= h {
		u.roundRect(x, y, fw, h, r, orange)
	}
}

// file draws a sheet of paper with a folded corner and three lines of text.
func (u ui) file(x, y, w, h int16, col color.RGBA) {
	const fold = 30
	u.roundRect(x, y, w, h, 8, col)
	for r := int16(0); r < fold; r++ {
		u.c.FillRectangle(x+w-fold+r, y+r, fold-r, 1, dark) // cut the corner
		u.c.FillRectangle(x+w-fold, y+r, r+1, 1, track)     // the flap folded over
	}
	for i := int16(0); i < 3; i++ {
		u.c.FillRectangle(x+16, y+54+i*20, w-32, 6, dark)
	}
}

// The screens. The file and its badge keep their place from one screen to the next, so
// nothing jumps when the state changes. A closed padlock on a file means: writing a file is
// locked. Open means it is allowed.
func (u ui) fileWithLock(fileCol, lockCol color.RGBA, open bool) {
	u.clear()
	u.file(100, 52, 92, 118, fileCol)
	// The badge: a disc in the state color with a thin dark rim, so it reads as laid on the file,
	// and a dark padlock on it.
	u.ring(192, 154, 37, 0, dark)
	u.ring(192, 154, 33, 0, lockCol)
	u.padlock(192, 160, 38, open, dark, lockCol)
}

func (u ui) readMode(refused bool) {
	lock := cyan
	if refused {
		lock = red // a file was dropped and ignored
	}
	u.fileWithLock(dim, lock, false)
}

func (u ui) writeMode() { u.fileWithLock(orange, orange, true) }
func (u ui) writing()   { u.writeMode(); u.bar(0, 1) }
func (u ui) done()      { u.clear(); u.badge(160, 125, 60, true, green) }
func (u ui) failed()    { u.clear(); u.badge(160, 125, 60, false, red) }

// fatal is the one screen that keeps a line of text: why the start failed.
func (u ui) fatal(msg string) {
	u.clear()
	u.badge(160, 100, 40, false, red)
	tinyfont.WriteLine(u.c, &freesans.Bold12pt7b, 20, 200, msg, light)
}
