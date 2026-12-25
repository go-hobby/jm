package config

import (
	"crypto/md5"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

type Mask func(string) string

func mask(a algorithm) (Mask, error) {
	p := a.Props
	if a.Type == "MD5" {
		return func(s string) string { return fmt.Sprintf("%x", md5.Sum([]byte(s+p["salt"]))) }, nil
	}
	ch := []rune(p["replace-char"])
	if len(ch) != 1 {
		return nil, errors.New("invalid replace-char")
	}
	var x, y int
	var e, f error
	special := p["special-chars"]
	switch a.Type {
	case "KEEP_FIRST_N_LAST_M", "MASK_FIRST_N_LAST_M":
		x, e = strconv.Atoi(p["first-n"])
		y, f = strconv.Atoi(p["last-m"])
	case "KEEP_FROM_X_TO_Y", "MASK_FROM_X_TO_Y":
		x, e = strconv.Atoi(p["from-x"])
		y, f = strconv.Atoi(p["to-y"])
		if x < 1 || x > y {
			return nil, errors.New("invalid mask range")
		}
	case "MASK_BEFORE_SPECIAL_CHARS", "MASK_AFTER_SPECIAL_CHARS":
		if special == "" {
			return nil, errors.New("empty special-chars")
		}
	default:
		return nil, fmt.Errorf("unsupported mask %q", a.Type)
	}
	if e != nil || f != nil || x < 0 || y < 0 {
		return nil, errors.New("invalid mask positions")
	}
	return func(s string) string {
		r := []rune(s)
		n := len(r)
		start, end := x, n-y
		switch a.Type {
		case "KEEP_FIRST_N_LAST_M", "MASK_FIRST_N_LAST_M":
			if x > n-y {
				return s
			}
		case "KEEP_FROM_X_TO_Y", "MASK_FROM_X_TO_Y":
			start = x - 1
			end = y
		default:
			left, _, found := strings.Cut(s, special)
			if !found {
				return s
			}
			k := len([]rune(left))
			start = 0
			end = k
			if a.Type == "MASK_AFTER_SPECIAL_CHARS" {
				start = k + len([]rune(special))
				end = n
			}
		}
		for i := range r {
			inside := i >= start && i < end
			if inside != (a.Type == "MASK_FIRST_N_LAST_M" || a.Type == "KEEP_FROM_X_TO_Y") {
				r[i] = ch[0]
			}
		}
		return string(r)
	}, nil
}
