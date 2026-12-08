package profile

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"claude-switch/pkg/config"
)

type ProfileItem struct {
	Name        string       `json:"name"`
	Path        string       `json:"path"`
	IsActive    bool         `json:"is_active"`
	AccountInfo *AccountInfo `json:"account_info"`
}

func GetDataDir() string {
	home, _ := os.UserHomeDir()
	custom := os.Getenv("CLAUDE_DATA_DIR")
	if custom != "" {
		return custom
	}
	return filepath.Join(home, "Library", "Application Support", "Claude")
}

func IsRunning() bool {
	cmd := exec.Command("pgrep", "-f", "Claude.app/Contents/")
	return cmd.Run() == nil
}

func QuitApp(force bool) error {
	if !IsRunning() {
		return nil
	}

	fmt.Println("Đang đóng Claude Desktop...")
	_ = exec.Command("osascript", "-e", `tell application "Claude" to quit`).Run()

	for i := 0; i < 20; i++ {
		if !IsRunning() {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}

	if IsRunning() {
		if force {
			_ = exec.Command("pkill", "-f", "Claude.app/Contents/").Run()
			time.Sleep(1 * time.Second)
		} else {
			return fmt.Errorf("Claude Desktop vẫn đang chạy. Hãy đóng app hoặc dùng --force")
		}
	}
	return nil
}

func GetActiveProfileName() string {
	dataDir := GetDataDir()
	target, err := os.Readlink(dataDir)
	if err != nil {
		return ""
	}
	return filepath.Base(target)
}

func ListProfiles() ([]ProfileItem, error) {
	profilesDir := config.GetProfilesDir()
	entries, err := os.ReadDir(profilesDir)
	if os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	activeName := GetActiveProfileName()
	var profiles []ProfileItem

	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		pName := entry.Name()
		pPath := filepath.Join(profilesDir, pName)

		accInfo := ExtractAccountInfo(pPath)
		profiles = append(profiles, ProfileItem{
			Name:        pName,
			Path:        pPath,
			IsActive:    pName == activeName,
			AccountInfo: accInfo,
		})
	}

	return profiles, nil
}

func ResolveProfile(query string) (*ProfileItem, error) {
	profiles, err := ListProfiles()
	if err != nil {
		return nil, err
	}
	if len(profiles) == 0 {
		return nil, fmt.Errorf("chưa có profile nào. Hãy chạy: claude-switch add")
	}

	queryLower := strings.ToLower(strings.TrimSpace(query))
	// 1. Exact match by Name or Email
	for _, p := range profiles {
		if strings.ToLower(p.Name) == queryLower || (p.AccountInfo != nil && strings.ToLower(p.AccountInfo.Email) == queryLower) {
			return &p, nil
		}
	}

	// 2. Prefix / Fuzzy match
	var matches []ProfileItem
	for _, p := range profiles {
		if strings.HasPrefix(strings.ToLower(p.Name), queryLower) ||
			(p.AccountInfo != nil && strings.Contains(strings.ToLower(p.AccountInfo.Email), queryLower)) {
			matches = append(matches, p)
		}
	}

	if len(matches) == 1 {
		return &matches[0], nil
	} else if len(matches) > 1 {
		var names []string
		for _, m := range matches {
			names = append(names, m.Name)
		}
		return nil, fmt.Errorf("tìm thấy nhiều profile khớp với '%s': %s. Hãy nhập cụ thể hơn", query, strings.Join(names, ", "))
	}

	return nil, fmt.Errorf("không tìm thấy profile nào khớp với '%s'", query)
}

func SwitchToProfile(target *ProfileItem, force bool) error {
	dataDir := GetDataDir()
	active := GetActiveProfileName()

	if active == target.Name && IsRunning() {
		fmt.Printf("Profile '%s' đã đang được sử dụng và Claude Desktop đang chạy.\n", target.Name)
		return nil
	}

	if err := QuitApp(force); err != nil {
		return err
	}

	// Ensure allowed_directories in extension
	if err := EnsureFilesystemExtensionConfig(target.Path); err != nil {
		fmt.Printf("⚠️  Cảnh báo: không thể cập nhật cấu hình extension filesystem: %v\n", err)
	}

	if fi, err := os.Lstat(dataDir); err == nil {
		if fi.Mode()&os.ModeSymlink == 0 && fi.IsDir() {
			// Real directory: back it up into profiles before replacing with symlink
			backupDir := filepath.Join(config.GetProfilesDir(), fmt.Sprintf("initial_backup_%d", time.Now().Unix()))
			if err := os.Rename(dataDir, backupDir); err != nil {
				return fmt.Errorf("không thể chuyển thư mục dữ liệu gốc sang backup: %w", err)
			}
		}
	}

	if err := ReplaceSymlinkAtomic(target.Path, dataDir); err != nil {
		return err
	}

	displayName := target.Name
	if target.AccountInfo != nil && target.AccountInfo.Email != "" {
		displayName = target.AccountInfo.Email
	}
	fmt.Printf("Đã chuyển sang profile '%s'. Đang mở Claude Desktop...\n", displayName)
	_ = exec.Command("open", "-a", "Claude").Run()

	return nil
}

// ReplaceSymlinkAtomic points link at target by creating a temp symlink in the
// same directory and renaming it over link, then verifies the result.
func ReplaceSymlinkAtomic(target, link string) error {
	tmpLink := filepath.Join(filepath.Dir(link), fmt.Sprintf(".%s.tmp.%d", filepath.Base(link), time.Now().UnixNano()))
	_ = os.Remove(tmpLink)
	if err := os.Symlink(target, tmpLink); err != nil {
		return fmt.Errorf("không thể tạo symlink tạm: %w", err)
	}
	if err := os.Rename(tmpLink, link); err != nil {
		_ = os.Remove(tmpLink)
		return fmt.Errorf("không thể cập nhật symlink %s: %w", link, err)
	}
	resolved, err := os.Readlink(link)
	if err != nil || resolved != target {
		return fmt.Errorf("xác minh symlink thất bại: %s trỏ tới %q, mong đợi %q", link, resolved, target)
	}
	return nil
}

// EnsureFilesystemExtensionConfig makes sure the handoffs folder is in the
// filesystem extension's allowed_directories. An existing file keeps every
// other field and its isEnabled value; only a missing file is created enabled.
func EnsureFilesystemExtensionConfig(profilePath string) error {
	settingsDir := filepath.Join(profilePath, "Claude Extensions Settings")
	configFile := filepath.Join(settingsDir, "ant.dir.ant.anthropic.filesystem.json")
	handoffsBase := config.GetBaseDir()

	cfg := map[string]any{}
	perm := os.FileMode(0644)
	if data, err := os.ReadFile(configFile); err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return fmt.Errorf("không đọc được %s, giữ nguyên file: %w", configFile, err)
		}
		if fi, err := os.Stat(configFile); err == nil {
			perm = fi.Mode().Perm()
		}
	} else if os.IsNotExist(err) {
		cfg["isEnabled"] = true
	} else {
		return err
	}

	userConfig, ok := cfg["userConfig"].(map[string]any)
	if !ok {
		if _, exists := cfg["userConfig"]; exists {
			return fmt.Errorf("userConfig trong %s có kiểu không hợp lệ, giữ nguyên file", configFile)
		}
		userConfig = map[string]any{}
	}
	var dirs []any
	if raw, exists := userConfig["allowed_directories"]; exists {
		list, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("allowed_directories trong %s có kiểu không hợp lệ, giữ nguyên file", configFile)
		}
		dirs = list
	}
	for _, d := range dirs {
		if s, ok := d.(string); ok && (s == handoffsBase || s == config.GetHandoffsDir()) {
			return nil
		}
	}

	userConfig["allowed_directories"] = append(dirs, handoffsBase)
	cfg["userConfig"] = userConfig
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		return err
	}
	tmp := configFile + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, configFile); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func RestartApp(force bool) error {
	active := GetActiveProfileName()
	if active == "" {
		return fmt.Errorf("chưa có profile nào đang hoạt động để restart")
	}
	p, err := ResolveProfile(active)
	if err != nil {
		return err
	}

	if err := QuitApp(force); err != nil {
		return err
	}

	if err := EnsureFilesystemExtensionConfig(p.Path); err != nil {
		fmt.Printf("⚠️  Cảnh báo: không thể cập nhật cấu hình extension filesystem: %v\n", err)
	}
	fmt.Printf("Đang khởi động lại Claude Desktop với profile '%s'...\n", p.Name)
	return exec.Command("open", "-a", "Claude").Run()
}

// RenameProfilesByEmail renames each profile folder to its account email.
// The caller must hold the switch lock. Claude Desktop is closed before the
// active profile is moved and reopened afterwards if it was running.
func RenameProfilesByEmail(force bool) error {
	profiles, err := ListProfiles()
	if err != nil {
		return err
	}

	activeName := GetActiveProfileName()
	dataDir := GetDataDir()
	wasRunning := false
	var errs []string

	for _, p := range profiles {
		if p.AccountInfo == nil || p.AccountInfo.Email == "" || p.Name == p.AccountInfo.Email {
			continue
		}
		newName := p.AccountInfo.Email
		if err := ValidateProfileName(newName); err != nil {
			fmt.Printf("Bỏ qua %s: %v\n", p.Name, err)
			continue
		}
		newPath := filepath.Join(filepath.Dir(p.Path), newName)
		if _, err := os.Lstat(newPath); err == nil {
			fmt.Printf("Bỏ qua %s: Thư mục %s đã tồn tại\n", p.Name, newName)
			continue
		}

		isActive := p.Name == activeName
		if isActive && IsRunning() {
			wasRunning = true
			if err := QuitApp(force); err != nil {
				return fmt.Errorf("cần đóng Claude Desktop trước khi đổi tên profile đang dùng: %w", err)
			}
		}

		fmt.Printf("Đổi tên profile: %s -> %s\n", p.Name, newName)
		if err := os.Rename(p.Path, newPath); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", p.Name, err))
			continue
		}
		if isActive {
			if err := ReplaceSymlinkAtomic(newPath, dataDir); err != nil {
				// Put the folder back so the existing symlink is valid again.
				if rbErr := os.Rename(newPath, p.Path); rbErr != nil {
					return fmt.Errorf("đổi symlink thất bại (%v) và không thể hoàn tác đổi tên (%v); dữ liệu đang ở %s", err, rbErr, newPath)
				}
				errs = append(errs, fmt.Sprintf("%s: %v (đã hoàn tác)", p.Name, err))
			}
		}
	}

	if wasRunning && !IsRunning() {
		_ = exec.Command("open", "-a", "Claude").Run()
	}
	if len(errs) > 0 {
		return fmt.Errorf("một số profile không đổi tên được: %s", strings.Join(errs, "; "))
	}
	return nil
}

func ValidateProfileName(name string) error {
	if name == "" {
		return fmt.Errorf("tên profile không được để trống")
	}
	if strings.HasPrefix(name, ".") || strings.Contains(name, "/") || strings.Contains(name, "\\") {
		return fmt.Errorf("tên profile '%s' không hợp lệ (không được chứa '/', '\\' hoặc bắt đầu bằng dấu '.')", name)
	}
	if filepath.Base(name) != name || filepath.Clean(name) != name {
		return fmt.Errorf("tên profile '%s' chứa đường dẫn không hợp lệ", name)
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' || r == '@' || r == '+') {
			return fmt.Errorf("tên profile '%s' chứa ký tự không hợp lệ (chỉ chấp nhận chữ, số, . _ - @ +)", name)
		}
	}
	return nil
}
