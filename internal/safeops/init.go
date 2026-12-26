package safeops

// registerSafeTools fills the shared registry. Each entry is the single
// source of a tool's description, schema and argument builder.
func init() {
	Register("ssh_safe_rm", "安全删除：移动到同文件系统回收站，不跟随通配符。", safeRMSchema(), buildSafeRM)
	Register("ssh_safe_write", "安全写文件：备份原文件、原子替换、保留权限。", safeWriteSchema(), buildSafeWrite)
	Register("ssh_safe_rsync", "安全 rsync：--delete 先 dry-run 并备份被删文件。", safeRsyncSchema(), buildSafeRsync)
	Register("ssh_safe_dd", "安全 dd：拒绝块设备，默认 dry-run。", safeDDSchema(), buildSafeDD)
	Register("ssh_safe_mkfs", "安全 mkfs：确认未挂载、二次确认、记录设备。", safeMkfsSchema(), buildSafeMkfs)
	Register("ssh_safe_mount", "安全 mount/umount：检查挂载点并记录回滚。", safeMountSchema(), buildSafeMount)
	Register("ssh_safe_chmod", "安全 chmod：保护系统路径并记录原权限。", safeChmodSchema(), buildSafeChmod)
	Register("ssh_safe_chown", "安全 chown：保护系统路径并记录原属主。", safeChownSchema(), buildSafeChown)
	Register("ssh_safe_kill", "安全 kill：PID/进程名匹配，拒绝关键进程。", safeKillSchema(), buildSafeKill)
	Register("ssh_safe_service", "安全服务操作：保护 sshd/systemd/network 并做健康检查。", safeServiceSchema(), buildSafeService)
	Register("ssh_safe_firewall", "安全防火墙：先备份规则，再执行命令。", safeFirewallSchema(), buildSafeFirewall)
	Register("ssh_safe_system", "安全系统操作：reboot/shutdown/sysctl，检查维护标记。", safeSystemSchema(), buildSafeSystem)
	Register("ssh_safe_account", "安全账户操作：备份 passwd/shadow/sudoers/sshd_config 并校验。", safeAccountSchema(), buildSafeAccount)
	Register("ssh_safe_package", "安全包操作：拒绝关键包，卸载前 dry-run 依赖。", safePackageSchema(), buildSafePackage)
	Register("ssh_safe_cron", "安全 crontab：修改前备份并展示 diff。", safeCronSchema(), buildSafeCron)
	Register("ssh_safe_config_set", "安全配置键修改：只改有校验器的配置（sshd_config/sudoers/sysctl），备份、校验、失败自动回滚。", safeConfigSetSchema(), buildSafeConfigSet)
}
