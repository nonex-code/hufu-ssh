package daemon

import "github.com/nonex-code/hufu-ssh/internal/version"

// versionValue is the build version reported in hello and server_info.
func versionValue() string { return version.Value }
