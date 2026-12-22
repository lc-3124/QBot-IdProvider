package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"golang.org/x/sys/unix"
	"gorm.io/gorm"

	"github.com/lc-3124/QBot-IdProvider/server/internal/admin"
	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

// runAdmin 实现内置的管理员账号子命令：qbot-idprovider admin create|passwd。
func runAdmin(args []string) error {
	if len(args) == 0 {
		return adminUsage()
	}
	switch args[0] {
	case "create":
		return runAdminCreate(args[1:])
	case "passwd":
		return runAdminPasswd(args[1:])
	case "help", "-h", "--help":
		adminUsage()
		return nil
	default:
		return fmt.Errorf("未知子命令 %q\n%s", args[0], adminUsageText())
	}
}

func adminUsageText() string {
	return "用法:\n" +
		"  qbot-idprovider admin create --username <name> [--password-stdin]\n" +
		"  qbot-idprovider admin passwd --username <name> [--password-stdin]\n"
}

func adminUsage() error {
	return errors.New(adminUsageText())
}

func runAdminCreate(args []string) error {
	fs := flag.NewFlagSet("admin create", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	username := fs.String("username", "", "管理员用户名")
	passwordStdin := fs.Bool("password-stdin", false, "从标准输入读取一行密码")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*username) == "" {
		return errors.New("缺少 --username")
	}
	password, err := readAdminPassword(*passwordStdin, true)
	if err != nil {
		return err
	}
	db, err := openAdminDB()
	if err != nil {
		return err
	}
	a, err := admin.CreateAdmin(db, *username, password)
	if err != nil {
		return err
	}
	fmt.Printf("管理员已创建: username=%s role=%s\n", a.Username, a.Role)
	return nil
}

func runAdminPasswd(args []string) error {
	fs := flag.NewFlagSet("admin passwd", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	username := fs.String("username", "", "管理员用户名")
	passwordStdin := fs.Bool("password-stdin", false, "从标准输入读取一行密码")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*username) == "" {
		return errors.New("缺少 --username")
	}
	password, err := readAdminPassword(*passwordStdin, false)
	if err != nil {
		return err
	}
	db, err := openAdminDB()
	if err != nil {
		return err
	}
	a, err := admin.SetAdminPassword(db, *username, password)
	if err != nil {
		return err
	}
	fmt.Printf("管理员密码已更新: username=%s\n", a.Username)
	return nil
}

func openAdminDB() (*gorm.DB, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	db, err := openDB(cfg, log)
	if err != nil {
		return nil, err
	}
	if err := db.AutoMigrate(model.AllModels()...); err != nil {
		return nil, fmt.Errorf("数据库迁移失败: %w", err)
	}
	return db, nil
}

func readAdminPassword(fromStdin, confirm bool) (string, error) {
	if fromStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("读取标准输入失败: %w", err)
		}
		pwd := strings.TrimRight(line, "\r\n")
		if pwd == "" {
			return "", errors.New("标准输入未提供密码")
		}
		if err := admin.ValidatePassword(pwd); err != nil {
			return "", err
		}
		return pwd, nil
	}
	pwd, err := readPasswordNoEcho("请输入管理员密码（至少 8 位）: ")
	if err != nil {
		return "", err
	}
	if confirm {
		again, err := readPasswordNoEcho("请再次输入密码: ")
		if err != nil {
			return "", err
		}
		if pwd != again {
			return "", errors.New("两次输入的密码不一致")
		}
	}
	if err := admin.ValidatePassword(pwd); err != nil {
		return "", err
	}
	return pwd, nil
}

// readPasswordNoEcho 在终端上关闭回显读取一行密码；非终端输入退化为普通读取一行。
func readPasswordNoEcho(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	fd := int(os.Stdin.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err == nil {
		term := *old
		term.Lflag &^= unix.ECHO
		term.Lflag |= unix.ICANON | unix.ISIG
		if err := unix.IoctlSetTermios(fd, unix.TCSETS, &term); err == nil {
			defer func() {
				_ = unix.IoctlSetTermios(fd, unix.TCSETS, old)
				fmt.Fprintln(os.Stderr)
			}()
			line, err := bufio.NewReader(os.Stdin).ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return "", err
			}
			return strings.TrimRight(line, "\r\n"), nil
		}
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	fmt.Fprintln(os.Stderr)
	return strings.TrimRight(line, "\r\n"), nil
}
