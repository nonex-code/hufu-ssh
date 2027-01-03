package proto

// FSFile is one entry of a directory listing (fs_list) or the single entry
// fs_stat answers with (Files holds it). The five fs_* operations ride the
// SFTP channel of a session — the same connection the shell already has, so
// there is no second login and no second credential (design #117).
type FSFile struct {
	Name string `json:"name"`
	// Path is the entry's full path, joined onto the directory that was
	// listed (or the path that was asked about).
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Mode  string `json:"mode"` // as ls prints it: "-rw-r--r--", "drwxr-xr-x"
	IsDir bool   `json:"is_dir,omitempty"`
	// IsLink is true when the entry itself is a symlink (fs_list and fs_stat
	// do not follow links: what the server holds is what is reported).
	IsLink  bool   `json:"is_link,omitempty"`
	ModTime string `json:"mod_time,omitempty"`
}
