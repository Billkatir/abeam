package main

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

// Notification text is written by strangers. It must stay text.
func TestHostileNotificationStaysText(t *testing.T) {
	evil := `]]></text><action activationType="protocol" arguments="http://x"/>$(calc) "@ & <b>` + "\x00\x1b"
	x := notifXML(Msg{Key: evil, Title: evil, Text: evil, App: evil, Reply: true}, "")
	d := xml.NewDecoder(strings.NewReader(x))
	actions := 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("invalid XML: %v\n%s", err, x)
		}
		if s, ok := tok.(xml.StartElement); ok && s.Name.Local == "action" {
			actions++
		}
	}
	if actions != 2 {
		t.Fatalf("want 2 actions, got %d", actions)
	}
}
