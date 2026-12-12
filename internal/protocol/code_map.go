package protocol

const CodeMapFeature = "runtime.code-map.v1"

func CodeMapInstructions() string {
	return " For impact questions (what calls, implements or references a symbol, or where it is defined), " +
		"ask lsp_query first and search the text after."
}
