package research

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"golang.org/x/net/html"
)

func markdown(page, address string) (string, error) {
	document, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrMarkup, err)
	}
	links := address
	if href := baseHref(document); href != "" {
		if from, err := url.Parse(address); err == nil {
			if to, err := from.Parse(href); err == nil {
				links = to.String()
			}
		}
	}
	dropInlinePictures(document)
	conv := converter.NewConverter(converter.WithPlugins(
		base.NewBasePlugin(),
		commonmark.NewCommonmarkPlugin(commonmark.WithListEndComment(false)),
		table.NewTablePlugin(),
	))
	for _, tag := range []string{"nav", "svg", "canvas", "template", "select"} {
		conv.Register.TagType(tag, converter.TagTypeRemove, converter.PriorityStandard)
	}
	out, err := conv.ConvertNode(document, converter.WithDomain(links))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrMarkup, err)
	}
	return string(out), nil
}

func baseHref(node *html.Node) string {
	for node := range node.Descendants() {
		if node.Type == html.ElementNode && node.Data == "base" {
			for _, attribute := range node.Attr {
				if attribute.Key == "href" {
					return strings.TrimSpace(attribute.Val)
				}
			}
		}
	}
	return ""
}

func dropInlinePictures(document *html.Node) {
	var inline []*html.Node
	for node := range document.Descendants() {
		if node.Type == html.ElementNode && node.Data == "img" {
			for _, attribute := range node.Attr {
				if attribute.Key == "src" && strings.HasPrefix(strings.TrimSpace(strings.ToLower(attribute.Val)), "data:") {
					inline = append(inline, node)
				}
			}
		}
	}
	for _, picture := range inline {
		alt := ""
		for _, attribute := range picture.Attr {
			if attribute.Key == "alt" {
				alt = attribute.Val
			}
		}
		picture.Parent.InsertBefore(&html.Node{Type: html.TextNode, Data: alt}, picture)
		picture.Parent.RemoveChild(picture)
	}
}
