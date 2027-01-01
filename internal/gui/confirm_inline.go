package gui

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// inlineConfirmBar is one destructive action waiting for its second click,
// drawn in the card or the row that asked for it (#513): what will be done,
// what that means, 确认 in the danger colour and 取消. It carries the look of
// the system pane's confirmation strip (systemConfirmStrip), so a destructive
// action is confirmed the same way wherever it was asked: the first click arms
// it, 确认 runs the action, 取消 folds it again. `key` is the key of the button
// that armed it; the two buttons are key+":yes" and key+":no".
func inlineConfirmBar(c *ui.Context, t *ui.Theme, key, what, means, yesLabel string, onYes, onNo func()) {
	if yesLabel == "" {
		yesLabel = tr("确认")
	}
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Padding(10, paddingCard).
		Radius(radiusCard).Background(t.Surface).Border(1, t.Danger).Children(func() {
		ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.Danger)
		ui.Column(c).Grow(1).Shrink(1).Gap(2).Children(func() {
			ui.Text(c, fmt.Sprintf(tr("将执行：%s"), what)).FontSize(fontSmall).Bold().
				TextColor(t.Danger).SingleLine().Tooltip(what)
			if means != "" {
				ui.Text(c, means).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine().Tooltip(means)
			}
		})
		systemDangerButton(c, t, key+":yes", yesLabel, what, onYes)
		ctButton(c, t, key+":no", tr("取消"), ctButtonPlain, tr("取消"), onNo)
	})
}
