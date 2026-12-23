// Generate the site's half-resolution previews from the staged Retina PNGs.
// This standalone Pages build step uses only the Go standard library.
package main

import (
	"image"
	"image/draw"
	"image/png"
	"log"
	"os"
	"path/filepath"
)

func preview(path, target string) error {
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	img, err := png.Decode(src)
	src.Close()
	if err != nil {
		return err
	}
	// Average each 2x2 group in premultiplied RGBA so corners stay transparent.
	pixels, ok := img.(*image.RGBA)
	if !ok {
		pixels = image.NewRGBA(img.Bounds())
		draw.Draw(pixels, pixels.Bounds(), img, image.Point{}, draw.Src)
	}
	dst := image.NewRGBA(image.Rect(0, 0, pixels.Rect.Dx()/2, pixels.Rect.Dy()/2))
	for y := 0; y < dst.Rect.Dy(); y++ {
		top := pixels.Pix[2*y*pixels.Stride:]
		bottom := top[pixels.Stride:]
		row := dst.Pix[y*dst.Stride:]
		for x := 0; x < dst.Rect.Dx(); x++ {
			for c := 0; c < 4; c++ {
				i := x*8 + c
				sum := int(top[i]) + int(top[i+4]) + int(bottom[i]) + int(bottom[i+4])
				row[x*4+c] = byte((sum + 2) / 4)
			}
		}
	}
	out, err := os.Create(target)
	if err != nil {
		return err
	}
	if err := png.Encode(out, dst); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func main() {
	for _, path := range os.Args[2:] {
		target := filepath.Join(os.Args[1], path)
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			log.Fatal(err)
		}
		if err := preview(path, target); err != nil {
			log.Fatalf("%s: %v", path, err)
		}
	}
}
