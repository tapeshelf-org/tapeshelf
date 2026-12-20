package label

import (
	"fmt"
	"strings"

	"github.com/signintech/gopdf"
)

// point is the unit of a PDF in millimetres.
const point = 25.4 / 72

// PDF returns a document with one A4 page for each sheet. The same sheets always
// give the same bytes: there is no date and no random id in it.
//
// The library writes coordinates with two decimals of a point. A dot of a 600 dpi
// printer is 0.12 points, so the bars stay exactly on the dots.
func PDF(sheets ...Sheet) ([]byte, error) {
	doc := &gopdf.GoPdf{}
	// gopdf.PageSizeA4 is rounded to whole points, which is not A4.
	doc.Start(gopdf.Config{PageSize: gopdf.Rect{W: SheetWidth / point, H: SheetHeight / point}})
	doc.SetInfo(gopdf.PdfInfo{Title: "Labels", Creator: "tapeshelf"})
	loaded := map[Font]bool{} // only the fonts that the sheets use
	for _, sheet := range sheets {
		// The same size as above, unless the sheet lies on its side.
		option := gopdf.PageOption{}
		if paper := sheet.Layout.paper(); paper.W > paper.H {
			option.PageSize = &gopdf.Rect{W: paper.W / point, H: paper.H / point}
		}
		doc.AddPageWithOption(option)
		for _, s := range sheet.Shapes {
			// The colour stays in effect until the next one on the page, so every
			// shape sets its own. After SetGrayFill, the library does not write
			// another colour for text. Black has only the one component that printers
			// turn into pure black, which bars need.
			doc.SetGrayFill(0)
			switch s := s.(type) {
			case Band:
				doc.SetFillColor(s.Colour.rgb())
				doc.RectFromUpperLeftWithStyle(s.X/point, s.Y/point, s.W/point, s.H/point, "F")
			case Area:
				for _, r := range s {
					doc.RectFromUpperLeftWithStyle(r.X/point, r.Y/point, r.W/point, r.H/point, "F")
				}
			case Text:
				if s.White {
					doc.SetGrayFill(1)
				}
				name := strings.TrimSuffix(fonts[s.Font].file, ".ttf")
				if !loaded[s.Font] {
					if err := doc.AddTTFFontData(name, s.Font.data()); err != nil {
						return nil, fmt.Errorf("add %s to the PDF: %w", fonts[s.Font].file, err)
					}
					loaded[s.Font] = true
				}
				if err := doc.SetFont(name, "", s.Size/point); err != nil {
					return nil, fmt.Errorf("set the font in the PDF: %w", err)
				}
				if s.Turn != 0 {
					doc.Rotate(-float64(s.Turn), s.X/point, s.Y/point) // it counts counterclockwise
				}
				doc.SetXY(s.X/point, s.Y/point)
				if err := doc.Text(s.Text); err != nil {
					return nil, fmt.Errorf("write text to the PDF: %w", err)
				}
				if s.Turn != 0 {
					doc.RotateReset()
				}
			}
		}
	}
	return doc.GetBytesPdfReturnErr()
}
