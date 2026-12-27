package gui

import "github.com/egoist/mygo/ui"

// scheduleState is the 定时任务 sub view's state (the crontab and systemd timer
// lists, the form being filled and the last answer). Reached through
// systemPane.scheduleState().
type scheduleState struct{}

// systemScheduleView renders the 定时任务 sub view of the 系统 pane.
func (a *App) systemScheduleView(c *ui.Context, t *ui.Theme, tb *terminalTab) {}

// refreshSystemSchedule re-reads the 定时任务 sub view.
func (a *App) refreshSystemSchedule(tb *terminalTab) {}
