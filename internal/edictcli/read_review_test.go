package edictcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
)

func TestNothingToChooseExitsZero(t *testing.T) {
	var out bytes.Buffer
	if code := needsChoice(&out, "receipt_id", []finished{}, 0); code != 0 || !strings.Contains(out.String(), `"candidates": []`) {
		t.Fatalf("exit %d, %q", code, out.String())
	}
	out.Reset()
	if code := needsChoice(&out, "receipt_id", []string{"a"}, 1); code != lane.ExitChoose {
		t.Fatalf("exit %d", code)
	}
}

func TestUnreadableItemsAreLeftOutAndCounted(t *testing.T) {
	var errOut bytes.Buffer
	items := []json.RawMessage{json.RawMessage(`{"envelope_id":"e1","state":"executing"}`), json.RawMessage(`"not an object"`)}
	got, raws := statuses(&errOut, "status", items)
	if len(got) != 1 || len(raws) != 1 || got[0].EnvelopeID != "e1" || !strings.Contains(errOut.String(), "left out 1 item") {
		t.Fatalf("%+v, %q", got, errOut.String())
	}
}

func TestServerIDsAreCleaned(t *testing.T) {
	if got := lane.Short("ünïcødé-\x1b[2J-1234"); got != "ünïcødé-" {
		t.Errorf("Short = %q", got)
	}
	table := environmentTable([]environment{{ID: "id\x1b[31m-1", Name: "prod"}})
	if strings.Contains(table, "\x1b") {
		t.Errorf("table = %q", table)
	}
}

func TestPickFailureExitsOne(t *testing.T) {
	var errOut bytes.Buffer
	if code := pickFailed(&bytes.Buffer{}, &errOut, "status", "envelope_id", []string{}, 0, errors.New("no tty")); code != 1 || !strings.Contains(errOut.String(), "no tty") {
		t.Fatalf("exit %d, %q", code, errOut.String())
	}
}
