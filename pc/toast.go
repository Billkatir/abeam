package main

import (
	"encoding/hex"
	"encoding/xml"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"git.sr.ht/~jackmordaunt/go-toast/v2/wintoast"
)

const appID = "Abeam"

// Toast XML is built here, and pushed with no fallback, on purpose. The
// library's toast.Notification.Push falls back to a PowerShell script with the
// text pasted into an expandable string, so a message containing $(...) would
// run as code. Do not switch to it.

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s)) // also replaces characters XML can't hold
	return b.String()
}

func initToasts(h *Hub, openUI func()) {
	exe, _ := os.Executable()
	if err := wintoast.SetAppData(wintoast.AppData{AppID: appID, GUID: "{6B0F0C53-7E0E-4B0B-9C0B-5B1D3B7C2E41}", ActivationExe: exe}); err != nil {
		log.Print("toast setup: ", err)
	}
	wintoast.SetActivationCallback(func(_, args string, data []wintoast.UserData) {
		verb, enc, _ := strings.Cut(args, ":")
		raw, _ := hex.DecodeString(enc)
		key := string(raw)
		switch verb {
		case "reply":
			for _, d := range data {
				if d.Key == "r" && strings.TrimSpace(d.Value) != "" {
					if err := h.send(Msg{T: "reply", Key: key, Text: d.Value}); err != nil {
						h.event("Reply not sent: %v", err)
						h.onInfo("Reply not sent", err.Error())
					}
				}
			}
		case "dismiss":
			h.send(Msg{T: "dismiss", Key: key})
		default:
			openUI()
		}
	})
	h.onNotif = func(m Msg) { go pushToast(notifXML(m, h.iconPath(m.Pkg))) }
	h.onInfo = func(title, body string) { go pushToast(infoXML(title, body)) }
}

func pushToast(x string) {
	if err := wintoast.Push(appID, x); err != nil {
		log.Print("toast: ", err)
	}
}

func infoXML(title, body string) string {
	return `<toast activationType="foreground" launch="open"><visual><binding template="ToastGeneric"><text>` +
		esc(title) + `</text><text>` + esc(body) + `</text></binding></visual><audio silent="true"/></toast>`
}

func notifXML(m Msg, icon string) string {
	key := hex.EncodeToString([]byte(m.Key))
	title := m.Title
	if title == "" {
		title = m.App
	}
	var b strings.Builder
	b.WriteString(`<toast activationType="foreground" launch="open"><visual><binding template="ToastGeneric">`)
	if icon != "" {
		if _, err := os.Stat(icon); err == nil {
			b.WriteString(`<image placement="appLogoOverride" src="` + esc((&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(icon)}).String()) + `"/>`)
		}
	}
	b.WriteString(`<text hint-maxLines="1">` + esc(clip(title, 100)) + `</text><text>` + esc(clip(m.Text, 300)) + `</text>`)
	b.WriteString(`<text placement="attribution">` + esc(clip(m.App, 40)) + `</text></binding></visual><actions>`)
	if m.Reply {
		b.WriteString(`<input id="r" type="text" placeHolderContent="Reply"/>`)
		b.WriteString(`<action activationType="foreground" content="Send" arguments="reply:` + key + `" hint-inputId="r"/>`)
	}
	b.WriteString(`<action activationType="foreground" content="Dismiss on phone" arguments="dismiss:` + key + `"/></actions></toast>`)
	return b.String()
}
