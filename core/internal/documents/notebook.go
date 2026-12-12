package documents

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

const maxOutputBytes = 16 << 10

var terminalCodes = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

type notebookFile struct {
	Cells    []notebookCell `json:"cells"`
	Metadata struct {
		Kernel struct {
			Language string `json:"language"`
		} `json:"kernelspec"`
		Language struct {
			Name string `json:"name"`
		} `json:"language_info"`
	} `json:"metadata"`
}

type notebookCell struct {
	Type    string           `json:"cell_type"`
	Source  lines            `json:"source"`
	Count   *int             `json:"execution_count"`
	Outputs []notebookOutput `json:"outputs"`
}

type notebookOutput struct {
	Type      string           `json:"output_type"`
	Text      lines            `json:"text"`
	Data      map[string]lines `json:"data"`
	Error     string           `json:"ename"`
	Value     string           `json:"evalue"`
	Traceback []string         `json:"traceback"`
}

type lines string

func (l *lines) UnmarshalJSON(data []byte) error {
	var list []string
	if json.Unmarshal(data, &list) == nil {
		*l = lines(strings.Join(list, ""))
		return nil
	}
	var text string
	if json.Unmarshal(data, &text) == nil {
		*l = lines(text)
	}
	return nil
}

func notebook(name string, data []byte) (*notebookFile, bool) {
	var file notebookFile
	if !strings.EqualFold(path.Ext(name), ".ipynb") || json.Unmarshal(data, &file) != nil || file.Cells == nil {
		return nil, false
	}
	return &file, true
}

func readNotebook(file *notebookFile, request Request) (Result, error) {
	header := "Jupyter notebook"
	if language := cmp.Or(file.Metadata.Language.Name, file.Metadata.Kernel.Language); language != "" {
		header += " (" + language + ")"
	}
	total := len(file.Cells)
	first, last, given := 1, total, false
	if request.Pages != "" {
		var err error
		if first, last, given, err = pageRange(request.Pages); err != nil {
			return Result{}, err
		}
		if first > total {
			return Result{}, fmt.Errorf("%w: the notebook has %s", ErrRequest, count(total, "cell"))
		}
		last = min(last, total)
	}
	if total == 0 {
		return Result{Kind: "ipynb", Text: header + " with no cells.\n"}, nil
	}
	result := Result{Kind: "ipynb"}
	picture := func(cell int, mediaType string, encoded lines) string {
		switch {
		case !request.Images:
			return "[picture: " + mediaType + "; read with images:true to see it]"
		case len(result.Pictures) == MaxPictures:
			return "[picture: " + mediaType + "; not attached, at most 3 per read; read fewer cells with pages]"
		}
		data, err := base64.StdEncoding.DecodeString(string(encoded))
		format := pictureFormat(data)
		if err != nil || format == "" {
			return "[picture: " + mediaType + "; not readable as a picture]"
		}
		read, err := readPicture(data, format)
		if err != nil {
			return "[picture: " + mediaType + "; not attached: " + err.Error() + "]"
		}
		attached := read.Pictures[0]
		attached.Name = fmt.Sprintf("cell-%d-%d.%s", cell, len(result.Pictures)+1, extension(strings.TrimPrefix(attached.MediaType, "image/")))
		result.Pictures = append(result.Pictures, attached)
		return "[picture: " + mediaType + ", attached]"
	}
	sections := make([]section, 0, last-first+1)
	for n := first; n <= last; n++ {
		cell := file.Cells[n-1]
		title := cell.Type
		if cell.Count != nil {
			title += fmt.Sprintf(" [%d]", *cell.Count)
		}
		var outputs []string
		for _, output := range cell.Outputs {
			text := ""
			switch output.Type {
			case "stream":
				text = clip(string(output.Text))
			case "error":
				text = clip(cmp.Or(terminalCodes.ReplaceAllString(strings.Join(output.Traceback, "\n"), ""), output.Error+": "+output.Value))
			default:
				text = richOutput(output.Data, func(mediaType string) string { return picture(n, mediaType, output.Data[mediaType]) })
			}
			if text != "" {
				outputs = append(outputs, text)
			}
		}
		text := strings.TrimRight(string(cell.Source), "\n")
		if len(outputs) > 0 {
			text += "\nOutput:\n" + strings.Join(outputs, "\n")
		}
		sections = append(sections, section{title: title, text: text})
	}
	text, _, notes := layout(header, "cell", total, first, given, sections)
	result.Text = withNotes(text, append(notes, "[Shown as cells; edit_file and write_file work on the notebook's JSON.]"))
	return result, nil
}

func richOutput(data map[string]lines, picture func(string) string) string {
	for _, mediaType := range []string{"image/png", "image/jpeg", "image/gif"} {
		if data[mediaType] != "" {
			return picture(mediaType)
		}
	}
	for _, mediaType := range []string{"text/plain", "text/markdown"} {
		if data[mediaType] != "" {
			return clip(string(data[mediaType]))
		}
	}
	if len(data) == 0 {
		return ""
	}
	return "[" + strings.Join(slices.Sorted(maps.Keys(data)), ", ") + " output]"
}

func clip(text string) string {
	text = strings.TrimRight(text, "\n")
	if len(text) <= maxOutputBytes {
		return text
	}
	kept := strings.TrimRight(cut(text, maxOutputBytes), "\n")
	return kept + fmt.Sprintf("\n[... %d more bytes of output]", len(text)-len(kept))
}
