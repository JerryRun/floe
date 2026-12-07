package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func ValidateDeskMeldPath(path string) error {
	if path == "" {
		return errors.New("请在 Floe 托盘菜单的「DeskMeld 设置」中选择 DeskMeld.exe")
	}
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Base(path), "DeskMeld.exe") {
		return errors.New("请选择 DeskMeld.exe 的完整路径")
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return errors.New("找不到 DeskMeld.exe，请在 Floe 托盘中更新路径")
	}
	return nil
}

func buildDeskMeldArgs(req terminalRequest, title, scriptPath, shellPath string) ([]string, error) {
	placement := req.Placement
	switch placement {
	case "":
		placement = "new-tab"
	case "new-tab", "split-right", "split-down":
	default:
		return nil, errors.New("DeskMeld 支持新标签页、当前窗格右侧和当前窗格下方")
	}
	return []string{"--open-terminal", placement, title, req.CWD, shellPath, scriptPath}, nil
}

func launchDeskMeldPowerShell(path string, req terminalRequest) error {
	args, err := buildDeskMeldArgs(req, "PowerShell", "", preferredPowerShell())
	if err != nil {
		return err
	}
	return startDeskMeld(path, args)
}

func (p *Preferences) LaunchDeskMeldPowerShell(placement string) error {
	path := p.DeskMeldPath()
	if err := ValidateDeskMeldPath(path); err != nil {
		return err
	}
	return launchDeskMeldPowerShell(path, terminalRequest{Placement: placement})
}

func startDeskMeld(path string, args []string) error {
	if runtime.GOOS != "windows" {
		return errors.New("DeskMeld 需要在 Windows 上运行")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = filepath.Dir(path)
	err := cmd.Run()
	if ctx.Err() != nil {
		return errors.New("DeskMeld 响应超时，请确认所选版本支持 Floe，并检查 DeskMeld 是否已启动")
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case 2:
			return errors.New("DeskMeld 无法读取指定的工作目录、PowerShell 或启动脚本")
		case 3:
			return errors.New("无法连接 DeskMeld 主窗口，请检查 DeskMeld 是否正常启动")
		case 4:
			return errors.New("DeskMeld 无法创建终端窗格")
		}
	}
	return err
}
