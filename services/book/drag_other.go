//go:build !windows && (!darwin || !cgo || ios)

package book

import "errors"

func nativeDrag([]string) error { return errors.New("当前系统暂不支持向外拖动") }
