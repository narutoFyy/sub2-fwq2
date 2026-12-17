package service

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
)

func sliderBlend(a, b color.RGBA, t float64) color.RGBA {
	t = math.Max(0, math.Min(1, t))
	mix := func(x, y uint8) uint8 { return uint8(float64(x)*(1-t) + float64(y)*t) }
	return color.RGBA{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), 255}
}

// Layered hills, a sun halo and orbital arcs vary independently of the cutout.
func sliderLandscape() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, sliderWidth, sliderHeight))
	sky := color.RGBA{69, 94, 169, 255}
	horizon := color.RGBA{255, 166, 140, 255}
	sun := color.RGBA{255, 238, 183, 255}
	hills := []color.RGBA{{171, 120, 152, 255}, {112, 101, 155, 255}, {68, 80, 135, 255}, {35, 55, 98, 255}}
	sx, sy := float64(40+sliderRandom(240)), float64(35+sliderRandom(40))
	phases := [4]float64{}
	for i := range phases {
		phases[i] = float64(sliderRandom(628)) / 100
	}
	for x := range sliderWidth {
		fx := float64(x)
		var heights [4]float64
		for i, p := range phases {
			heights[i] = 86 + float64(i)*19 + 15*math.Sin(fx/49+p) + 6*math.Sin(fx/16+2*p) + 3*math.Cos(fx/6+p)
		}
		for y := range sliderHeight {
			fy := float64(y)
			c := sliderBlend(sky, horizon, fy/103+0.09*math.Cos(fx/62+phases[0]))
			d := math.Hypot(fx-sx, fy-sy)
			c = sliderBlend(c, sun, math.Max(20-d, 0.46-d/144))
			if math.Abs(d-34) < 0.7 || math.Abs(d-47) < 0.6 {
				c = sliderBlend(c, sun, 0.4)
			}
			for i, h := range heights {
				if fy >= h {
					c = sliderBlend(hills[i], sun, 0.17-(fy-h)/125)
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
	for range 65 {
		x, y, r := sliderRandom(sliderWidth), sliderRandom(sliderHeight), 1+sliderRandom(3)
		for dx := -r; dx <= r; dx++ {
			for dy := -r; dy <= r; dy++ {
				if dx*dx+dy*dy <= r*r {
					img.SetRGBA(x+dx, y+dy, sliderBlend(img.RGBAAt(x+dx, y+dy), sun, 0.38))
				}
			}
		}
	}
	return img
}

// Signed distance to a square with two tabs and two sockets.
func sliderEdge(x, y float64) float64 {
	box := math.Max(math.Abs(x-21), math.Abs(y-27)) - 15
	tabs := math.Min(math.Hypot(x-21, y-10), math.Hypot(x-38, y-27)) - 7
	sockets := math.Min(math.Hypot(x-8, y-27), math.Hypot(x-21, y-40)) - 6
	return math.Max(math.Min(box, tabs), -sockets)
}

func sliderImages(x, y int) (string, string, error) {
	bg := sliderLandscape()
	piece := image.NewRGBA(image.Rect(0, 0, sliderSize, sliderSize))
	draw.Draw(piece, piece.Bounds(), bg, image.Pt(x, y), draw.Src)
	dark := color.RGBA{12, 17, 35, 255}
	light := color.RGBA{255, 255, 255, 255}
	for j := range sliderSize {
		// A translucent, top-lit recess keeps the landscape visible even
		// deep inside the cutout. Vary the shade across flat sunlit areas.
		shade := 0.72 - 0.17*float64(j)/sliderSize
		for i := range sliderSize {
			d := sliderEdge(float64(i), float64(j))
			c := piece.RGBAAt(i, j)
			shadow := math.Max(0.82-0.3*d, 0.3-0.06*d)
			hole := sliderBlend(c, dark, math.Min(shade, shadow))
			bg.SetRGBA(x+i, y+j, sliderBlend(hole, light, 0.78-math.Abs(d)))
			if d > 0.5 {
				piece.SetRGBA(i, j, color.RGBA{})
			} else {
				piece.SetRGBA(i, j, sliderBlend(c, light, 2+d))
			}
		}
	}
	a, err := sliderPNG(bg)
	if err != nil {
		return "", "", err
	}
	b, err := sliderPNG(piece)
	return a, b, err
}

func sliderPNG(img image.Image) (string, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
