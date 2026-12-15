//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// Заглушки для запуска тестов и разработки не на Windows.

type RegApp struct{ Version, Publisher, Location string }

func prepCmd(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func killTree(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
func gracefulClose(pid int)                    { _ = syscall.Kill(pid, syscall.SIGTERM) }
func pidAlive(pid int) bool                    { return syscall.Kill(pid, 0) == nil }
func isAdmin() bool                            { return os.Geteuid() == 0 }
func relaunchAsAdmin(args []string) bool       { return false }
func readInstalled() map[string]RegApp         { return map[string]RegApp{} }
func policyDriversBlocked() bool               { return false }
func findBrowser() string                      { return "" }
func openTarget(t string) error                { return exec.Command("xdg-open", t).Start() }
func rebootSystem() error                      { return errors.New("только Windows") }
func activitySample(root int) (uint64, uint64) { return 0, 0 }

var defaultSampler func(int) (uint64, uint64) = nil

// windowsBuild — номер сборки Windows (в тестах — Windows 11 24H2).
func windowsBuild() int { return 26100 }
