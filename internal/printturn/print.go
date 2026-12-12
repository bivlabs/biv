package printturn

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/bivlabs/biv/core/protocol"
)

func ExitCode(outcome protocol.RunOutcome) int {
	return protocol.ReceiptExit(outcome)
}

func Text(w io.Writer, receipt protocol.TurnReceipt) error {
	text := receipt.Report
	line := func(s string) {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += s + "\n"
	}
	if len(receipt.ToolsNotOffered) != 0 {
		line("Tools not offered: " + strings.Join(receipt.ToolsNotOffered, ", "))
	}
	if receipt.PicturesKept > 0 {
		line(fmt.Sprintf("Pictures not sent: %d", receipt.PicturesKept))
	}
	_, err := io.WriteString(w, text)
	return err
}

func JSON(w io.Writer, receipt protocol.TurnReceipt) error {
	return json.NewEncoder(w).Encode(receipt)
}

func Diagnostics(w io.Writer, receipt protocol.TurnReceipt, log []byte) error {
	if w == nil {
		return nil
	}
	_, err := fmt.Fprintf(w, "exit=%d report_bytes=%d log_bytes=%d\n", ExitCode(receipt.Outcome), len(receipt.Report), len(log))
	return err
}
