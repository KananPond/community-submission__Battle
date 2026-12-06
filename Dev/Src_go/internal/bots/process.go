// Package bots 提供两种「营长」实现：进程内参考 bot 与子进程 bot 适配器。
//
// 两者实现同一个 sim.Commander 接口，区别只在传输层。
package bots

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"firefight/internal/protocol"
	"firefight/internal/sim"
)

// ProcessBot 用子进程跑一个 bot，走 R-8.4 的 stdin/stdout 逐行 JSON。
//
// 与一次性调用的区别是**长连接**——一个 bot 进程从开局活到结束，每回合读一帧 State、
// 回一帧 Orders。这也是将来 Go 引擎接同一个 bot 的方式。
type ProcessBot struct {
	name    string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  *bufio.Reader
	timeout time.Duration

	// stdout 只能由常驻 readLoop 一个 goroutine 读，保证帧对齐；
	// Plan 只从 lines 收行。超时留下的迟到回复记在 late，下一帧先丢弃。
	lines chan []byte
	late  int
	done  chan struct{}

	mu     sync.Mutex
	closed bool
	errBuf []byte
}

// ProcessOptions 是子进程 bot 的启动参数。
type ProcessOptions struct {
	Name    string
	Command string
	Args    []string
	Dir     string
	Timeout time.Duration
}

// NewProcess 启动一个子进程 bot。
func NewProcess(o ProcessOptions) (*ProcessBot, error) {
	if o.Timeout <= 0 {
		o.Timeout = 8 * time.Second
	}
	cmd := exec.Command(o.Command, o.Args...)
	cmd.Dir = o.Dir

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 bot %s 失败：%w", o.Name, err)
	}

	b := &ProcessBot{
		name:    o.Name,
		cmd:     cmd,
		stdin:   stdin,
		stdout:  bufio.NewReaderSize(stdout, 64*1024),
		timeout: o.Timeout,
		lines:   make(chan []byte, 8),
		done:    make(chan struct{}),
	}
	go b.readLoop()

	// 收走 stderr，避免管道写满把 bot 卡死
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := stderr.Read(buf)
			if n > 0 {
				b.mu.Lock()
				b.errBuf = append(b.errBuf, buf[:n]...)
				if len(b.errBuf) > 4000 {
					b.errBuf = b.errBuf[len(b.errBuf)-4000:]
				}
				b.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	return b, nil
}

// Name 返回 bot 名字。
func (b *ProcessBot) Name() string { return b.name }

// Plan 下发一帧 State，等一帧 Orders。
//
// 超时当作「这回合它没说话」，但进程留着，下一回合再试。
// **超时后必须把这一帧的读操作收尾**，否则下一帧会读到上一帧的残留，
// 造成命令永久错位一帧——比赛里这等于判错命令。
func (b *ProcessBot) Plan(view *protocol.State) (*protocol.Orders, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return emptyOrders(), nil
	}
	// 上一帧超时遗留的迟到回复：本帧先丢弃，避免命令错位一帧
	late := b.late
	b.late = 0
	b.mu.Unlock()

	line, err := protocol.EncodeLine(view)
	if err != nil {
		return emptyOrders(), err
	}
	if _, err := fmt.Fprintf(b.stdin, "%s\n", line); err != nil {
		return emptyOrders(), nil // 进程刚死，EPIPE
	}

	// R-8.3：单回合超时只作废该回合、进程保留，所以这里不 kill；
	// 记下欠几个回复，下一帧先把这些迟到行丢掉，保证帧对齐。
	timer := time.After(b.timeout)
	for {
		select {
		case data, ok := <-b.lines:
			if !ok {
				return emptyOrders(), nil // 进程已退出
			}
			if late > 0 {
				late--
				continue
			}
			orders, err := protocol.DecodeOrders(data)
			if err != nil {
				return emptyOrders(), nil
			}
			return orders, nil
		case <-timer:
			b.mu.Lock()
			b.late += late + 1
			b.mu.Unlock()
			return emptyOrders(), nil
		}
	}
}

// readLoop 是**唯一**的 stdout 读者：把每行送进 lines，进程退出或 IO 出错则关闭 lines。
func (b *ProcessBot) readLoop() {
	for {
		select {
		case <-b.done:
			return
		default:
		}
		line, err := b.stdout.ReadBytes('\n')
		if err != nil {
			close(b.lines)
			return
		}
		select {
		case b.lines <- line:
		case <-b.done:
			return
		}
	}
}

// Close 结束进程。
func (b *ProcessBot) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	close(b.done)
	b.mu.Unlock()

	_ = b.stdin.Close()
	if b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
	}
	_ = b.cmd.Wait()
	return nil
}

// Stderr 返回最近收集的 stderr（诊断用）。
func (b *ProcessBot) Stderr() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.errBuf)
}

func emptyOrders() *protocol.Orders {
	return &protocol.Orders{Orders: []protocol.Order{}}
}

// ErrNotImplemented 表示外层忘了注入 commander。
var ErrNotImplemented = errors.New("commander 未实现")

// 确保 ProcessBot 满足 sim.Commander。
var _ sim.Commander = (*ProcessBot)(nil)

// decodeOne 是给测试用的单行解析。
func decodeOne(r io.Reader) (json.RawMessage, error) {
	lr := protocol.NewLineReader(r)
	line, ok := lr.Next()
	if !ok {
		return nil, lr.Err()
	}
	return protocol.DecodeLine(line)
}
