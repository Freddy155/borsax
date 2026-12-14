package api

import (
	"bytes"
	_ "embed"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-pdf/fpdf"

	"borsax/internal/market"
	"borsax/internal/store"
)

//go:embed NotoNaskhArabic-Regular.ttf
var notoNaskh []byte

// shortcut: Arabic is drawn without letter shaping, upgrade when a description is unreadable.

type pdfCol struct {
	title string
	width float64
	align string
}

var statementCols = []pdfCol{
	{"Symbol", 24, "L"},
	{"Name", 58, "L"},
	{"Qty", 22, "R"},
	{"Avg cost", 26, "R"},
	{"Last", 26, "R"},
	{"Value", 32, "R"},
	{"Cost", 28, "R"},
	{"Unrealized", 32, "R"},
	{"Weight", 29, "R"},
}

func renderStatement(row store.Statement) ([]byte, error) {
	loc, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		loc = time.UTC
	}
	pdf := fpdf.New("L", "mm", "A4", "")
	pdf.SetCompression(false)
	pdf.SetAutoPageBreak(false, 0)
	pdf.SetMargins(10, 10, 10)
	pdf.SetTitle("Statement of holdings "+row.Account, false)
	pdf.AddUTF8FontFromBytes("Noto", "", notoNaskh)
	if err := pdf.Error(); err != nil {
		return nil, err
	}
	pdf.AddPage()
	pdf.SetFont("Helvetica", "", 10)
	writeStatementHeading(pdf, row, loc)
	writeStatementHeader(pdf)
	for i, line := range row.Lines {
		if pdf.GetY() > 186 {
			pdf.AddPage()
			writeStatementHeader(pdf)
		}
		writeStatementRow(pdf, lineValues(line), i%2 == 1)
	}
	if len(row.Lines) == 0 {
		writeStatementRow(pdf, []string{"No holdings", "", "", "", "", "", "", "", ""}, false)
	}
	if pdf.GetY() > 186 {
		pdf.AddPage()
		writeStatementHeader(pdf)
	}
	writeStatementRow(pdf, totalValues(row.Lines, row.Totals), true)
	writeStatementFooter(pdf, row, loc)
	if err := pdf.Error(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeStatementHeading(pdf *fpdf.Fpdf, row store.Statement, loc *time.Location) {
	pdf.SetFont("Helvetica", "", 16)
	pdf.CellFormat(0, 8, "Statement of holdings", "", 1, "L", false, 0, "")
	pdf.SetFont("Helvetica", "", 10)
	pdf.CellFormat(0, 6, "Account "+row.Account, "", 1, "L", false, 0, "")
	pdf.CellFormat(0, 6, "Generated "+row.AsOf.In(loc).Format("2 Jan 2006 15:04 MST"), "", 1, "L", false, 0, "")
	pdf.CellFormat(0, 6, "Amounts in EGP", "", 1, "L", false, 0, "")
	pdf.Ln(2)
}

func writeStatementHeader(pdf *fpdf.Fpdf) {
	pdf.SetFillColor(230, 230, 230)
	titles := make([]string, len(statementCols))
	for i, col := range statementCols {
		titles[i] = col.title
	}
	writeCells(pdf, titles, true)
}

func writeStatementRow(pdf *fpdf.Fpdf, values []string, fill bool) {
	if fill {
		pdf.SetFillColor(245, 245, 245)
	}
	writeCells(pdf, values, fill)
}

func writeCells(pdf *fpdf.Fpdf, values []string, fill bool) {
	for i, col := range statementCols {
		text := ""
		if i < len(values) {
			text = values[i]
		}
		if hasNonLatin(text) {
			pdf.SetFont("Noto", "", 8)
		} else {
			pdf.SetFont("Helvetica", "", 8)
		}
		pdf.CellFormat(col.width, 7, text, "1", 0, col.align, fill, 0, "")
	}
	pdf.Ln(-1)
}

func writeStatementFooter(pdf *fpdf.Fpdf, row store.Statement, loc *time.Location) {
	pdf.Ln(4)
	pdf.SetFont("Helvetica", "", 8)
	imported := row.ImportedAt.In(loc).Format("2 Jan 2006 15:04 MST")
	generated := row.AsOf.In(loc).Format("2 Jan 2006 15:04 MST")
	pdf.MultiCell(0, 4, fmt.Sprintf(
		"Quantities and average cost are the Mubasher import at %s. Last prices are BorsaX quotes at %s.",
		imported, generated), "", "L", false)
}

func lineValues(line market.StatementLine) []string {
	return []string{
		line.Symbol,
		clipRunes(line.Description, 36),
		quantityText(line.Quantity),
		strconv.FormatFloat(line.AvgCost, 'f', 2, 64),
		money(line.Last),
		money(line.MarketValue),
		strconv.FormatFloat(line.Cost, 'f', 2, 64),
		money(line.Unrealized),
		weightText(line.Weight),
	}
}

func totalValues(lines []market.StatementLine, totals market.StatementTotals) []string {
	return []string{"Total", "", "", "", "", money(totals.MarketValue), strconv.FormatFloat(totals.Cost, 'f', 2, 64), money(totals.Unrealized), totalWeight(lines)}
}

func totalWeight(lines []market.StatementLine) string {
	var sum float64
	n := 0
	for _, line := range lines {
		if line.Weight == nil {
			continue
		}
		n++
		shown, _ := strconv.ParseFloat(strconv.FormatFloat(*line.Weight, 'f', 1, 64), 64)
		sum += shown
	}
	if n == 0 {
		return ""
	}
	return strconv.FormatFloat(sum, 'f', 1, 64) + "%"
}

func money(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', 2, 64)
}

func weightText(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', 1, 64) + "%"
}

func quantityText(v float64) string {
	if v == math.Trunc(v) {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strconv.FormatFloat(v, 'f', 4, 64)
}

func hasNonLatin(s string) bool {
	for _, r := range s {
		if r > 255 {
			return true
		}
	}
	return false
}

func pdfAccount(account string) string {
	var b strings.Builder
	for _, r := range account {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "statement"
	}
	return b.String()
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-3]) + "..."
}
