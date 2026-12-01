package runner

import (
	"reflect"
	"testing"
	"unicode/utf16"
)

func TestParseWSLVerboseList(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		want WSLDistroStatus
	}{
		{"wsl1_default", "\r\n  NAME STATE VERSION\r\n* Ubuntu-24.04 Running 1\r\n", WSLDistroStatus{Registered: true, Version: 1}},
		{"wsl2", "NAME STATE VERSION\n  Ubuntu-24.04 Stopped 2\n", WSLDistroStatus{Registered: true, Version: 2}},
		{"chinese", "名称 状态 版本\n* Ubuntu-24.04 正在 运行 2\nUbuntu-22.04 已停止 1\n", WSLDistroStatus{Registered: true, Version: 2, OtherUbuntu: []string{"Ubuntu-22.04"}}},
		{"localized_spaces", "NOM ÉTAT VERSION\n*ubuntu-24.04 En cours d’exécution 1\n", WSLDistroStatus{Registered: true, Version: 1}},
		{"other_ubuntu", "NAME STATE VERSION\n* Ubuntu Running 2\nUbuntu-22.04 Stopped 1\nubuntu stopped 2\nDebian Running 2\n", WSLDistroStatus{OtherUbuntu: []string{"Ubuntu", "Ubuntu-22.04"}}},
		{"empty", "\r\n\n", WSLDistroStatus{}},
		{"headings_only", "名称 状态 版本\nNAME STATE VERSION\n", WSLDistroStatus{}},
		{"no_distros", "Windows Subsystem for Linux has no installed distributions.\n适用于 Linux 的 Windows 子系统没有已安装的分发。\n", WSLDistroStatus{}},
		{"invalid_versions", "Ubuntu-24.04 Stopped 3\nUbuntu-24.04 2\nUbuntu-22.04 Stopped VERSION\n", WSLDistroStatus{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wide := make([]byte, 0, len(tc.text)*2)
			for _, unit := range utf16.Encode([]rune(tc.text)) {
				wide = append(wide, byte(unit), byte(unit>>8))
			}
			for _, encoding := range []struct {
				name string
				data []byte
			}{{"utf8", []byte(tc.text)}, {"utf16le", wide}, {"utf16le_bom", append([]byte{0xff, 0xfe}, wide...)}} {
				t.Run(encoding.name, func(t *testing.T) {
					if got := parseWSLVerboseList(encoding.data); !reflect.DeepEqual(got, tc.want) {
						t.Fatalf("got %+v, want %+v", got, tc.want)
					}
				})
			}
		})
	}
}
