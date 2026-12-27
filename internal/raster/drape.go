package raster

import "image"

// Drape lays a grey picture on the canvas so that its corners fall on the given
// places: upper left, upper right and lower left.
func (c *Canvas) Drape(m *image.Gray, ul, ur, ll Point, alpha float64) {
	w, h := float64(m.Rect.Dx()), float64(m.Rect.Dy())
	pts := c.scaled([]Point{ul, ur, ll})
	o := pts[0]
	a, b := Point{pts[1].X - o.X, pts[1].Y - o.Y}, Point{pts[2].X - o.X, pts[2].Y - o.Y}
	det := a.X*b.Y - a.Y*b.X
	if det == 0 || w < 1 || h < 1 {
		return
	}
	xs, ys := []float64{o.X, o.X + a.X, o.X + b.X, o.X + a.X + b.X}, []float64{o.Y, o.Y + a.Y, o.Y + b.Y, o.Y + a.Y + b.Y}
	x0, x1, y0, y1 := xs[0], xs[0], ys[0], ys[0]
	for i := range xs {
		x0, x1, y0, y1 = min(x0, xs[i]), max(x1, xs[i]), min(y0, ys[i]), max(y1, ys[i])
	}
	al := uint32(alpha*255 + 0.5)
	// Steps in the picture for one pixel of the canvas to the right and down.
	du, dv := b.Y/det*w, -a.Y/det*h
	at := func(x, y int) uint32 {
		x, y = min(max(x, 0), m.Rect.Dx()-1), min(max(y, 0), m.Rect.Dy()-1)
		return uint32(m.Pix[y*m.Stride+x])
	}
	for y := max(0, int(y0)); y <= min(c.PH-1, int(y1)); y++ {
		px, py := max(0, int(x0)), float64(y)+0.5-o.Y
		ex := float64(px) + 0.5 - o.X
		u, v := (ex*b.Y-py*b.X)/det*w, (py*a.X-ex*a.Y)/det*h
		for x := px; x <= min(c.PW-1, int(x1)); x, u, v = x+1, u+du, v+dv {
			if u < 0 || v < 0 || u >= w || v >= h {
				continue
			}
			// Between the four nearest pixels.
			fu, fv := u-0.5, v-0.5
			iu, iv := int(fu+1)-1, int(fv+1)-1
			gu, gv := uint32((fu-float64(iu))*256), uint32((fv-float64(iv))*256)
			g := (at(iu, iv)*(256-gu)+at(iu+1, iv)*gu)*(256-gv) + (at(iu, iv+1)*(256-gu)+at(iu+1, iv+1)*gu)*gv
			k := uint8(g >> 16)
			c.blend(y*c.PW+x, RGB{k, k, k}, al)
		}
	}
}
