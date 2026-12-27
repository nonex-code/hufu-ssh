package gui

import "github.com/egoist/mygo/ui"

// scheduleState is the 定时任务 tab's own state (the crontab and systemd timer
// lists, the form being filled and the last answer). Reached through
// opsState.scheduleState().
type scheduleState struct{}

// opsScheduleView renders the 定时任务 tab of the 运维 window.
func (a *App) opsScheduleView(c *ui.Context, t *ui.Theme, op *opsState) {}
