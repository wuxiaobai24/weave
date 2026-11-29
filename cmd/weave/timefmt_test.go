package main

import "testing"

// TestFormatTSLocal 校验 CLI 把库里的 UTC 字符串转成本地时间显示。
func TestFormatTSLocal(t *testing.T) {
	// tsLayout 写法：UTC 原值 06:10，本地时区 +08:00 应显示 14:10。
	if got := formatTS("2026-11-29T06:10:00.000000+00:00"); got != "2026-11-29 14:10" {
		t.Fatalf("formatTS = %q", got)
	}
	// 无时区后缀的写法按 UTC 解释，不能原样当成本地时间。
	if got := formatTS("2026-11-29T06:10:00.123456789"); got != "2026-11-29 14:10" {
		t.Fatalf("formatTS 无时区 = %q", got)
	}
}

// TestFormatTSFallback 校验解析不了的值原样截断、空串仍是空串。
func TestFormatTSFallback(t *testing.T) {
	if got := formatTS(""); got != "" {
		t.Fatalf("formatTS 空串 = %q", got)
	}
	if got := formatTS("2026-11-29 06:10 之类的乱码尾巴"); got != "2026-11-29 06:10" {
		t.Fatalf("formatTS 兜底 = %q", got)
	}
}

// TestShortDateLocal 校验取日期也走本地时区，UTC 深夜不会落到前一天。
func TestShortDateLocal(t *testing.T) {
	// UTC 2026-11-28 17:30 在本地是 11-29 01:30。
	if got := shortDate("2026-11-28T17:30:00.000000+00:00"); got != "2026-11-29" {
		t.Fatalf("shortDate = %q", got)
	}
	if got := shortDate(""); got != "" {
		t.Fatalf("shortDate 空串 = %q", got)
	}
}
