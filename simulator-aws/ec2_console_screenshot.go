package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"net/http"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/e6qu/sockerless-cloud/sim"
)

// The screen is an 80x25 text console in basicfont's 7x13 cells.
const (
	ec2ScreenColumns = 80
	ec2ScreenRows    = 25
	// "The image is generated in JPG format and is no larger than 100 kb."
	ec2ScreenshotMaxBytes = 100 * 1024
)

// ec2ScreenText lays the tail of the console output out as the screen shows
// it: control sequences dropped, tabs expanded and long lines wrapped.
func ec2ScreenText(console string) []string {
	var rows []string
	for _, raw := range strings.Split(strings.ReplaceAll(console, "\r\n", "\n"), "\n") {
		runes := []rune(raw)
		line := []rune{}
		for i := 0; i < len(runes); i++ {
			c := runes[i]
			switch {
			case c == 0x1b:
				// A CSI sequence ends at its final byte, 0x40–0x7e.
				if i+1 < len(runes) && runes[i+1] == '[' {
					i += 2
					for i < len(runes) && (runes[i] < 0x40 || runes[i] > 0x7e) {
						i++
					}
				}
			case c == '\t':
				line = append(line, []rune(strings.Repeat(" ", 8-len(line)%8))...)
			case c == '\r':
				line = line[:0]
			case c < 0x20 || c == 0x7f:
			default:
				line = append(line, c)
			}
		}
		for len(line) > ec2ScreenColumns {
			rows = append(rows, string(line[:ec2ScreenColumns]))
			line = line[ec2ScreenColumns:]
		}
		rows = append(rows, string(line))
	}
	for len(rows) > 0 && rows[len(rows)-1] == "" {
		rows = rows[:len(rows)-1]
	}
	if len(rows) > ec2ScreenRows {
		rows = rows[len(rows)-ec2ScreenRows:]
	}
	return rows
}

func ec2RenderScreenshot(console string) ([]byte, error) {
	face := basicfont.Face7x13
	cellW, cellH := face.Advance, face.Height
	img := image.NewRGBA(image.Rect(0, 0, ec2ScreenColumns*cellW, ec2ScreenRows*cellH))
	draw.Draw(img, img.Bounds(), image.Black, image.Point{}, draw.Src)
	d := font.Drawer{Dst: img, Src: image.NewUniform(color.RGBA{0xc0, 0xc0, 0xc0, 0xff}), Face: face}
	for row, text := range ec2ScreenText(console) {
		d.Dot = fixed.P(0, row*cellH+face.Ascent)
		d.DrawString(text)
	}
	for quality := 90; quality > 0; quality -= 10 {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, err
		}
		if b.Len() <= ec2ScreenshotMaxBytes {
			return b.Bytes(), nil
		}
	}
	return nil, fmt.Errorf("the screen does not fit %d bytes", ec2ScreenshotMaxBytes)
}

func handleGetConsoleScreenshot(w http.ResponseWriter, r *http.Request) {
	instanceID := r.FormValue("InstanceId")
	if instanceID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter InstanceId", http.StatusBadRequest)
		return
	}
	inst, ok := ec2RequireInstance(w, instanceID)
	if !ok {
		return
	}
	// "This feature is not supported for … Bare metal instances … Instances
	// powered by Arm-based Graviton processors."
	if _, size := ec2InstanceFamily(inst.InstanceType); strings.HasPrefix(size, "metal") || ec2InstanceTypeIsGraviton(inst.InstanceType) {
		ec2ErrorXML(w, "UnsupportedOperation", fmt.Sprintf("The instance type '%s' does not support console screenshots.", inst.InstanceType), http.StatusBadRequest)
		return
	}
	if inst.State != "running" {
		ec2ErrorXML(w, "IncorrectInstanceState", fmt.Sprintf("The instance '%s' is not in the 'running' state.", instanceID), http.StatusBadRequest)
		return
	}
	console, err := ec2ConsoleOutput(r.Context(), instanceID)
	if err != nil {
		ec2ErrorXML(w, "InternalError", "An internal error has occurred", http.StatusInternalServerError)
		return
	}
	shot, err := ec2RenderScreenshot(console)
	if err != nil {
		ec2ErrorXML(w, "InternalError", "An internal error has occurred", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetConsoleScreenshotResponse %s><requestId>%s</requestId><instanceId>%s</instanceId><imageData>%s</imageData></GetConsoleScreenshotResponse>`,
		ec2Xmlns(), sim.NewUUID(), instanceID, base64.StdEncoding.EncodeToString(shot))
}
