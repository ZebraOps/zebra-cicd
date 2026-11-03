package timeutil

import (
	"database/sql/driver"
	"encoding/json"
	"testing"
	"time"
)

func TestJSONTimeMarshalJSON(t *testing.T) {
	cases := []struct {
		name string
		in   JSONTime
		want string
	}{
		{"零值输出空串", JSONTime{}, `""`},
		{"正常时间", JSONTime(time.Date(2026, 11, 4, 9, 8, 7, 0, time.UTC)), `"2026-11-04 09:08:07"`},
		{"丢弃毫秒", JSONTime(time.Date(2026, 1, 2, 3, 4, 5, 999999999, time.UTC)), `"2026-01-02 03:04:05"`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.in.MarshalJSON()
			if err != nil {
				t.Fatalf("MarshalJSON: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("MarshalJSON = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestJSONTimeUnmarshalJSON(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string // 期望的 String() 结果，空表示零值
		wantErr bool
	}{
		{"正常时间", `"2026-11-04 09:08:07"`, "2026-11-04 09:08:07", false},
		{"null 保持零值", `null`, "", false},
		{"空串保持零值", `""`, "", false},
		{"格式不符", `"2026-11-04T09:08:07Z"`, "", true},
		{"非字符串", `12345`, "", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got JSONTime
			err := got.UnmarshalJSON([]byte(tc.in))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望错误，实际为 nil（值=%v）", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("UnmarshalJSON(%s): %v", tc.in, err)
			}
			want := tc.want
			if want == "" {
				want = "0001-01-01 00:00:00"
			}
			if got.String() != want {
				t.Fatalf("解析结果 = %q, want %q", got.String(), want)
			}
		})
	}
}

func TestJSONTimeJSONRoundTrip(t *testing.T) {
	type payload struct {
		At JSONTime `json:"at"`
	}
	in := payload{At: JSONTime(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))}

	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(raw) != `{"at":"2026-07-01 12:00:00"}` {
		t.Fatalf("序列化结果 = %s", raw)
	}

	var out payload
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if time.Time(out.At).Unix() != time.Time(in.At).Unix() {
		t.Fatalf("往返后不相等: %v vs %v", out.At, in.At)
	}
}

func TestJSONTimeValue(t *testing.T) {
	cases := []struct {
		name      string
		in        JSONTime
		wantZero  bool
		wantValue driver.Value
	}{
		{"零值写库为 NULL", JSONTime{}, true, nil},
		{"正常时间写库为 time.Time", JSONTime(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)), false, time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.in.Value()
			if err != nil {
				t.Fatalf("Value: %v", err)
			}
			if tc.wantZero {
				if got != nil {
					t.Fatalf("Value = %v, want nil", got)
				}
				return
			}
			gotTime, ok := got.(time.Time)
			if !ok {
				t.Fatalf("Value 类型 = %T, want time.Time", got)
			}
			if !gotTime.Equal(tc.wantValue.(time.Time)) {
				t.Fatalf("Value = %v, want %v", gotTime, tc.wantValue)
			}
		})
	}
}

func TestJSONTimeScan(t *testing.T) {
	want := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)

	cases := []struct {
		name    string
		in      interface{}
		wantStr string
		wantErr bool
	}{
		{"nil 保持零值", nil, "0001-01-01 00:00:00", false},
		{"time.Time", want, "2026-05-06 07:08:09", false},
		{"字符串", "2026-05-06 07:08:09", "2026-05-06 07:08:09", false},
		{"[]byte", []byte("2026-05-06 07:08:09"), "2026-05-06 07:08:09", false},
		{"字符串格式错误", "2026/05/06", "", true},
		{"未知类型忽略", 12345, "0001-01-01 00:00:00", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got JSONTime
			err := got.Scan(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatal("期望错误，实际为 nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("Scan: %v", err)
			}
			if got.String() != tc.wantStr {
				t.Fatalf("Scan 结果 = %q, want %q", got.String(), tc.wantStr)
			}
		})
	}
}

func TestParseAndFormatTime(t *testing.T) {
	const text = "2026-11-04 01:02:03"

	parsed, err := ParseTime(text)
	if err != nil {
		t.Fatalf("ParseTime: %v", err)
	}
	if got := FormatTime(parsed); got != text {
		t.Fatalf("FormatTime = %q, want %q", got, text)
	}

	if _, err := ParseTime("2026-11-04T01:02:03Z"); err == nil {
		t.Fatal("RFC3339 不应被 ParseTime 接受")
	}
	if got := FormatTime(time.Time{}); got != "0001-01-01 00:00:00" {
		t.Fatalf("零值 FormatTime = %q", got)
	}
}

func TestNow(t *testing.T) {
	got := time.Time(Now())
	if d := time.Since(got); d < 0 || d > time.Minute {
		t.Fatalf("Now() 偏离当前时间过多: %v", d)
	}
}
