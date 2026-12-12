package parts

import "strings"

func FitText(text string, width int) string {
	clean := strings.Join(strings.Fields(oneLine(text)), " ")
	if clean == "" || width < 1 {
		return ""
	}
	return briefTrim(clean, width)
}
