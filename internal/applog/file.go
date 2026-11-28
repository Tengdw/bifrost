package applog

import (
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"
)

var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)

func midnightAfter(at time.Time) time.Time {
	local := at.In(beijing)
	return time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, beijing)
}

// Open 用于长期运行的服务。独占锁防止两个进程同时轮转同一文件。
func Open(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("lock log file: %w", err)
	}
	writer := &lumberjack.Logger{Filename: path, MaxSize: 32, MaxAge: 14, MaxBackups: 30, Compress: true}
	// 停机跨日时先归档昨天的内容，再写入今天的第一条记录。
	info, err := os.Stat(path)
	switch {
	case err == nil && info.Size() > 0 && !time.Now().Before(midnightAfter(info.ModTime())):
		err = writer.Rotate()
	case err == nil || errors.Is(err, os.ErrNotExist):
		_, err = writer.Write(nil)
	}
	if err != nil {
		writer.Close()
		lock.Close()
		return nil, err
	}

	previous := slog.Default()
	oldOutput, oldFlags := log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewJSONHandler(io.MultiWriter(os.Stderr, fileOutput{writer}), &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			if err, ok := attr.Value.Any().(error); ok {
				return slog.String("reason", FailureReason(err))
			}
			return attr
		},
	})))
	// 标准库可能记录任意请求文本，仅将显式结构化事件写入持久文件。
	log.SetOutput(oldOutput)
	log.SetFlags(oldFlags)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			timer := time.NewTimer(time.Until(midnightAfter(time.Now())))
			select {
			case <-stop:
				timer.Stop()
				return
			case <-timer.C:
				if err := writer.Rotate(); err != nil {
					fmt.Fprintln(os.Stderr, "application log rotation failed")
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-done
		slog.SetDefault(previous)
		log.SetOutput(oldOutput)
		log.SetFlags(oldFlags)
		writer.Close()
		lock.Close()
	}, nil
}

type fileOutput struct{ io.Writer }

func (w fileOutput) Write(data []byte) (int, error) {
	n, err := w.Writer.Write(data)
	if err != nil {
		fmt.Fprintln(os.Stderr, "application log file write failed")
	}
	return n, err
}
