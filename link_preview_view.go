package main

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"gorex/locales"
)

// fitImageSize scales an image of natural dimensions (natW, natH) to fit
// within (maxW, maxH) while preserving aspect ratio and never enlarging.
func fitImageSize(natW, natH, maxW, maxH float32) (w, h float32) {
	if natW <= 0 || natH <= 0 || maxW <= 0 || maxH <= 0 {
		return 0, 0
	}
	scale := float32(1)
	if natW > maxW {
		scale = min(scale, maxW/natW)
	}
	if natH > maxH {
		scale = min(scale, maxH/natH)
	}
	return natW * scale, natH * scale
}

// previewPanelWidth computes a balanced Side Preview width that leaves at
// least panesMinW for the terminal panes beside it.
func previewPanelWidth(winW float32) float32 {
	if winW <= 0 {
		return 380
	}
	w := min(max(winW*0.38, previewMinW), previewMaxW)
	avail := winW - panesMinW - gap*3
	if avail < w {
		w = max(avail, 240)
	}
	return w
}

// previewMarkdownTheme returns the Markdown theme for Side Preview using only
// k.text and k.textMuted (never k.textFaint) so ink stays readable on glass.
func (pv *linkPreview) previewMarkdownTheme(k *colors) *markdown.Theme {
	key := themeKey{fontBody, k.text, k.textMuted, k.textMuted, k.accent, k.panelBorder}
	if pv.mdTheme != nil && pv.mdKey == key {
		return pv.mdTheme
	}
	th := &markdown.Theme{
		FontSize: fontBody, Text: k.text, Strong: k.text, Muted: k.textMuted, Link: k.accent,
		Code: k.text, CodeBackground: k.hover,
		QuoteBar: k.panelBorder, QuoteText: k.textMuted, Rule: k.panelBorder,
		CodeBlockBackground: k.hover, CodeBlockBorder: k.panelBorder,
		TableBorder: k.panelBorder, TableHeader: k.hover, Checkbox: k.accent,
	}
	for i := range th.Headings {
		th.Headings[i].Color = k.text
	}
	th.Headings[5].Color = k.textMuted
	pv.mdTheme, pv.mdKey = th, key
	return th
}

// linkPreviewPanel draws the right-hand Side Preview panel beside the panes.
func (a *App) linkPreviewPanel(c *ui.Context, k *colors) {
	pv := a.preview
	if pv == nil {
		return
	}
	winW, winH := c.Size()
	panelW := previewPanelWidth(winW)
	r := a.cardR()
	panel := ui.Column(c.Key("link-preview")).Width(panelW).Shrink(0).MinHeight(0).
		Radius(r).Border(1, k.panelBorder).Clip().
		Focusable().FocusRing(false).Role(ui.RoleRegion).Label(pv.name)
	glassPanel(panel, k)
	raisedShadow(panel, k)
	if pv.wantFocus {
		panel.Focus()
		pv.wantFocus = false
	}
	panel.OnShortcut(0, ui.KeyEscape, func() { a.closePreview() })

	panel.Children(func() {
		a.linkPreviewHeader(c, k, pv)
		a.linkPreviewBody(c, k, pv, panelW, winH)
	})
}

func (a *App) linkPreviewHeader(c *ui.Context, k *colors, pv *linkPreview) {
	ui.Column(c).Shrink(0).Padding(10, 12).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(k.panelBorder).Children(func() {
		// Top row: icon, file name, optional remote host / line badge, close button.
		ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
			glyphIcon(c, previewHeaderIcon(pv), 15, k.textMuted)
			ui.Text(c, pv.name).FontSize(fontCallout).FontWeight(600).TextColor(k.text).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Label(pv.name)
			if pv.hostLabel != "" {
				ui.Row(c).Padding(2, 6).Radius(radiusS).Background(k.hover).Shrink(0).Children(func() {
					ui.Text(c, pv.hostLabel).FontSize(fontCaption).FontWeight(500).TextColor(k.textMuted).
						SingleLine().Label(pv.hostLabel)
				})
			}
			if pv.line > 0 {
				badge := locales.PreviewLineBadge(pv.line)
				ui.Row(c).Padding(2, 6).Radius(radiusS).Background(k.hover).Shrink(0).Children(func() {
					ui.Text(c, badge).FontSize(fontCaption).FontWeight(500).TextColor(k.textMuted).
						SingleLine().Label(badge)
				})
			}
			closeBtn := iconButton(c, k, "x", locales.PreviewClose(), 26, 14).
				Tooltip(locales.PreviewClose() + "  Esc")
			if closeBtn.Clicked() {
				a.later(c, a.closePreview)
			}
		})
		// Second row: full path + prominent "Open in Default App" button.
		ui.Row(c).Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
			ui.Text(c, pv.displayPath).FontSize(fontFootnote).TextColor(k.textMuted).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(pv.displayPath).Label(pv.displayPath)
			if pv.localPath != "" {
				if previewOpenButton(c, k).Clicked() {
					a.openPreviewExternal()
				}
			}
		})
	})
}

func previewHeaderIcon(pv *linkPreview) string {
	switch {
	case pv.state == previewError || pv.state == previewFallback:
		return "circle-alert"
	case pv.state == previewLoading:
		return "cloud-download"
	case pv.kind == previewMarkdown:
		return "sticky-note"
	case pv.kind == previewText:
		return "file-code"
	default:
		return "eye"
	}
}

// previewOpenButton draws the prominent "Open in Default App" button.
func previewOpenButton(c *ui.Context, k *colors) ui.Element {
	label := locales.PreviewOpenDefault()
	b := ui.Row(c.Key("preview-open-default")).Height(26).Padding(0, 10).Gap(6).
		Radius(radiusM).AlignItems(ui.Center).Shrink(0).
		Cursor(ui.CursorPointer).Role(ui.RoleButton).Label(label).Tooltip(label)
	bg := k.accent
	if b.Pressed() {
		bg = k.accentPressed
	} else if b.Hovered() {
		bg = k.accentHover
	}
	b.Background(bg)
	fg := accentText(c.Theme().Dark)
	b.Children(func() {
		glyphIcon(c, "square-arrow-out-up-right", 13, fg)
		ui.Text(c, label).FontSize(fontSubhead).FontWeight(500).TextColor(fg).SingleLine()
	})
	return b
}

func (a *App) linkPreviewBody(c *ui.Context, k *colors, pv *linkPreview, panelW, winH float32) {
	switch pv.state {
	case previewLoading:
		a.linkPreviewLoadingBody(c, k, pv)
	case previewError, previewFallback:
		a.linkPreviewStatusBody(c, k, pv)
	case previewReady:
		a.linkPreviewReadyBody(c, k, pv, panelW, winH)
	}
}

func (a *App) linkPreviewLoadingBody(c *ui.Context, k *colors, pv *linkPreview) {
	ui.Column(c).Grow(1).MinHeight(0).Padding(20).Gap(12).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		glyphIcon(c, "cloud-download", 24, k.textMuted)
		ui.Text(c, locales.PreviewDownloading(pv.hostLabel)).FontSize(fontBody).FontWeight(600).
			TextColor(k.text).TextAlign(ui.Center)
		if x := pv.transfer; x != nil {
			ui.Box(c).Width(220).Height(4).Radius(capsule(4)).Background(k.pressed).Draw(func(pt *ui.Painter, b ui.Rect) {
				if x.size > 0 {
					b.W *= float32(x.done) / float32(x.size)
					pt.Fill(b, k.accent, 2)
				}
			})
			progress := "…"
			if x.size > 0 {
				progress = locales.PaneTransferProgress(byteSize(x.done), byteSize(x.size))
			}
			ui.Text(c, progress).FontSize(fontFootnote).TextColor(k.textMuted)
			if x.cancel != nil && ui.Button(c.Key("preview-cancel"), locales.PaneTransferCancel()).Clicked() {
				x.cancel()
				a.later(c, a.closePreview)
			}
		}
	})
}

func (a *App) linkPreviewStatusBody(c *ui.Context, k *colors, pv *linkPreview) {
	ui.Column(c).Grow(1).MinHeight(0).Padding(20).Gap(10).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		iconCol := k.danger
		if pv.state == previewFallback {
			iconCol = k.attention
		}
		glyphIcon(c, "circle-alert", 24, iconCol)
		ui.Text(c, pv.title).FontSize(fontTitle).FontWeight(600).TextColor(k.text).TextAlign(ui.Center)
		if pv.detail != "" {
			ui.Text(c, pv.detail).FontSize(fontBody).TextColor(k.textMuted).TextAlign(ui.Center).LineHeight(1.35).MaxWidth(320)
		}
		if pv.localPath != "" {
			ui.Row(c).Margin(6, 0, 0, 0).Children(func() {
				if ui.PrimaryButton(c.Key("preview-status-open"), locales.PreviewOpenDefault()).Clicked() {
					a.openPreviewExternal()
				}
			})
		}
	})
}

func (a *App) linkPreviewReadyBody(c *ui.Context, k *colors, pv *linkPreview, panelW, winH float32) {
	if pv.empty {
		ui.Column(c).Grow(1).MinHeight(0).Padding(20).Gap(10).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.PreviewEmptyFile()).FontSize(fontBody).TextColor(k.textMuted).TextAlign(ui.Center)
		})
		return
	}

	sc := ui.Scroll(c.Key("preview-scroll")).Grow(1).MinHeight(0)
	sc.Children(func() {
		switch pv.kind {
		case previewImage:
			maxW := max(panelW-24, 160)
			maxH := max(winH-180, 180)
			w, h := fitImageSize(float32(pv.imgW), float32(pv.imgH), maxW, maxH)
			ui.Column(c).Padding(12).Gap(10).AlignItems(ui.Center).Children(func() {
				if pv.image != nil && w > 0 && h > 0 {
					ui.Image(c, pv.image).Size(w, h).Radius(radiusS).Label(pv.name)
				}
				meta := byteSize(pv.fileSize)
				if pv.imgW > 0 && pv.imgH > 0 {
					meta = fmt.Sprintf("%d × %d · %s", pv.imgW, pv.imgH, meta)
				}
				ui.Text(c, meta).FontSize(fontFootnote).TextColor(k.textMuted)
			})
		case previewMarkdown:
			pv.md.Theme = pv.previewMarkdownTheme(k)
			maxW := max(panelW-28, 160)
			pv.md.Block = func(c *ui.Context, d *parser.Document, i int) bool {
				return a.renderPreviewMarkdownBlock(c, k, pv, d, i, maxW)
			}
			ui.Column(c).Padding(12, 14).Children(func() {
				markdown.View(c, pv.text, &pv.md)
			})
		case previewText:
			ui.Column(c).Padding(12, 14).Gap(8).Children(func() {
				ui.Text(c, pv.text).Font(monoFamily()).FontSize(fontSubhead).TextColor(k.text).LineHeight(1.4)
			})
		}
	})
}

func (a *App) renderPreviewMarkdownBlock(c *ui.Context, k *colors, pv *linkPreview, d *parser.Document, i int, maxW float32) bool {
	if d.Block(i).Kind != parser.Paragraph {
		return false
	}
	items, ok := markdownImageItems(d.Inlines(i))
	if !ok {
		return false
	}
	ui.Column(c).Gap(8).AlignSelf(ui.Stretch).Children(func() {
		for _, item := range items {
			a.renderPreviewMarkdownImageItem(c, k, pv, item, maxW)
		}
	})
	return true
}

func (a *App) renderPreviewMarkdownImageItem(c *ui.Context, k *colors, pv *linkPreview, item mdImageItem, maxW float32) {
	label := strings.TrimSpace(item.alt)
	if label == "" {
		label = pathBaseAny(item.dest)
	}
	if label == "" {
		label = item.dest
	}
	if item.pending {
		a.renderPreviewMarkdownImageCard(c, k, "loader-circle", k.textMuted, label, locales.PreviewImageLoading(), "")
		return
	}
	entry := a.previewMarkdownImage(c, pv, item.dest)
	entry.mu.Lock()
	state := entry.state
	src, w, h := entry.src, entry.w, entry.h
	errText, errIcon, errWarn, external := entry.errText, entry.errIcon, entry.errWarn, entry.external
	entry.mu.Unlock()

	switch state {
	case previewImageLoading:
		icon := "loader-circle"
		msg := locales.PreviewImageLoading()
		if pv.isRemote() {
			icon = "cloud-download"
			msg = locales.PreviewImageRemoteLoading(pv.hostLabel)
		}
		a.renderPreviewMarkdownImageCard(c, k, icon, k.textMuted, label, msg, "")

	case previewImageReady:
		dw, dh := fitImageSize(w, h, maxW, maxW*3)
		if src == nil || dw <= 0 || dh <= 0 {
			a.renderPreviewMarkdownImageCard(c, k, "circle-alert", k.attention, label, locales.PreviewImageFailedTitle(), "")
			return
		}
		if item.linkDest != "" {
			box := ui.Column(c).Cursor(ui.CursorPointer).Role(ui.RoleLink).Label(label)
			if item.title != "" {
				box.Tooltip(item.title)
			}
			if box.Clicked() {
				a.openPreviewMarkdownLink(pv, item.linkDest)
			}
			box.Children(func() {
				ui.Image(c, src).Size(dw, dh).Radius(radiusS).Label(label)
			})
			return
		}
		img := ui.Image(c, src).Size(dw, dh).Radius(radiusS).Label(label)
		if item.title != "" {
			img.Tooltip(item.title)
		}

	case previewImageError:
		iconCol := k.danger
		if external != "" {
			iconCol = k.textMuted
		} else if errWarn {
			iconCol = k.attention
		}
		a.renderPreviewMarkdownImageCard(c, k, cmp.Or(errIcon, "circle-alert"), iconCol, label, errText, external)
	}
}

func (a *App) renderPreviewMarkdownImageCard(c *ui.Context, k *colors, icon string, iconCol ui.Color, title, detail, externalURL string) {
	card := ui.Row(c).Padding(8, 10).Gap(8).Radius(radiusS).
		Background(k.hover).Border(1, k.panelBorder).AlignItems(ui.Center).AlignSelf(ui.Stretch)
	if externalURL != "" {
		card.Cursor(ui.CursorPointer).Role(ui.RoleButton).Label(title).Tooltip(externalURL)
		if card.Clicked() {
			a.openExternal(externalURL)
		}
	} else {
		card.Role(ui.RoleImage).Label(title)
	}
	card.Children(func() {
		glyphIcon(c, icon, 14, iconCol)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(fontSubhead).FontWeight(500).TextColor(k.text).
				SingleLine().Ellipsis("…")
			if detail != "" {
				ui.Text(c, detail).FontSize(fontFootnote).TextColor(k.textMuted).LineHeight(1.3)
			}
		})
	})
}
