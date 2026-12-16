// SPDX-License-Identifier: MIT
package models

import (
	"math"
)

var (
	imagenetMean = [3]float32{0.485, 0.456, 0.406}
	imagenetStd  = [3]float32{0.229, 0.224, 0.225}
)

func sampleCoord(index, source, target int) float64 {
	scale := float64(source) / float64(target)
	v := (float64(index)+0.5)*scale - 0.5
	if v < 0 {
		return 0
	}
	maxV := float64(source - 1)
	if v > maxV {
		return maxV
	}
	return v
}

func lerp64(a, b, w float64) float64 {
	return a + (b-a)*w
}

// PreprocessRGBA matches @photoia/ml-catalog/src/image.ts preprocessImage byte-for-byte:
// bilinearly resizes RGBA pixels to targetW x targetH and normalizes RGB into NCHW float32.
func PreprocessRGBA(rgba []byte, srcW, srcH, targetW, targetH int) []float32 {
	plane := targetW * targetH
	tensor := make([]float32, plane*3)

	if srcW == targetW && srcH == targetH {
		for i := 0; i < plane; i++ {
			base := i * 4
			for c := 0; c < 3; c++ {
				v := float32(rgba[base+c]) / 255.0
				tensor[c*plane+i] = (v - imagenetMean[c]) / imagenetStd[c]
			}
		}
		return tensor
	}

	mapX := make([]float64, targetW)
	for x := 0; x < targetW; x++ {
		mapX[x] = sampleCoord(x, srcW, targetW)
	}
	for y := 0; y < targetH; y++ {
		sy := sampleCoord(y, srcH, targetH)
		y0 := int(math.Floor(sy))
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		wy := sy - float64(y0)
		row0 := y0 * srcW
		row1 := y1 * srcW
		for x := 0; x < targetW; x++ {
			sx := mapX[x]
			x0 := int(math.Floor(sx))
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			wx := sx - float64(x0)
			i00 := (row0 + x0) * 4
			i10 := (row0 + x1) * 4
			i01 := (row1 + x0) * 4
			i11 := (row1 + x1) * 4
			dst := y*targetW + x
			for c := 0; c < 3; c++ {
				top := lerp64(float64(rgba[i00+c]), float64(rgba[i10+c]), wx)
				bot := lerp64(float64(rgba[i01+c]), float64(rgba[i11+c]), wx)
				px := math.Round(lerp64(top, bot, wy))
				v := float32(px) / 255.0
				tensor[c*plane+dst] = (v - imagenetMean[c]) / imagenetStd[c]
			}
		}
	}
	return tensor
}

// TensorToMask matches @photoia/ml-catalog/src/image.ts tensorToMask:
// min-max normalizes the 2D model output and bilinearly resizes to dstW x dstH 8-bit alpha mask.
func TensorToMask(output []float32, srcW, srcH, dstW, dstH int) []byte {
	n := srcW * srcH
	if n > len(output) {
		n = len(output)
	}
	minV := float32(math.Inf(1))
	maxV := float32(math.Inf(-1))
	for i := 0; i < n; i++ {
		v := output[i]
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	rng := maxV - minV
	norm := make([]float64, srcW*srcH)
	if rng > 1e-8 {
		inv := 1.0 / float64(rng)
		for i := 0; i < n; i++ {
			norm[i] = float64(output[i]-minV) * inv
		}
	}

	mask := make([]byte, dstW*dstH)
	mapX := make([]float64, dstW)
	for x := 0; x < dstW; x++ {
		mapX[x] = sampleCoord(x, srcW, dstW)
	}
	for y := 0; y < dstH; y++ {
		sy := sampleCoord(y, srcH, dstH)
		y0 := int(math.Floor(sy))
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		wy := sy - float64(y0)
		row0 := y0 * srcW
		row1 := y1 * srcW
		for x := 0; x < dstW; x++ {
			sx := mapX[x]
			x0 := int(math.Floor(sx))
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			wx := sx - float64(x0)
			top := lerp64(norm[row0+x0], norm[row0+x1], wx)
			bot := lerp64(norm[row1+x0], norm[row1+x1], wx)
			val := int(math.Round(lerp64(top, bot, wy) * 255.0))
			if val < 0 {
				val = 0
			} else if val > 255 {
				val = 255
			}
			mask[y*dstW+x] = byte(val)
		}
	}
	return mask
}
