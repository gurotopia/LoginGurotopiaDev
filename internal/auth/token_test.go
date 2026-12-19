package auth

import (
	"encoding/base64"
	"testing"
	"time"
)

func TestBuildTokens(t *testing.T) {
	login := BuildLoginToken("clienttok", "Akio", "secret")
	decoded := DecodeBase64Lenient(login)
	want := "_token=clienttok&growId=Akio&password=secret&reg=0"
	if decoded != want {
		t.Fatalf("login token = %q, want %q", decoded, want)
	}

	reg := BuildRegisterToken("clienttok", "NewUser", "pw")
	decoded = DecodeBase64Lenient(reg)
	want = "_token=clienttok&growId=NewUser&password=pw&reg=1"
	if decoded != want {
		t.Fatalf("register token = %q, want %q", decoded, want)
	}
}

func TestDecodeBase64Lenient(t *testing.T) {
	want := "_token=abc&growId=x"
	enc := base64.StdEncoding.EncodeToString([]byte(want))
	cases := []string{
		enc,
		" " + enc[:4] + "\n" + enc[4:] + "\r\n",
		enc[:len(enc)-1], // missing padding
	}
	for _, c := range cases {
		if got := DecodeBase64Lenient(c); got != want {
			t.Fatalf("DecodeBase64Lenient(%q) = %q, want %q", c, got, want)
		}
	}
	if DecodeBase64Lenient("") != "" {
		t.Fatalf("empty decode should be empty")
	}
	urlSafe := base64.RawURLEncoding.EncodeToString([]byte(want))
	if got := DecodeBase64Lenient(urlSafe); got != want {
		t.Fatalf("url-safe decode = %q, want %q", got, want)
	}
}

func TestRefreshToken(t *testing.T) {
	newClient := EncodeBase64("new-client-data")
	decoded := "_token=old&growId=Akio&password=secret&reg=0"
	want := "_token=" + newClient + "&growId=Akio&password=secret&reg=0"
	if got := RefreshToken(decoded, "new-client-data"); got != want {
		t.Fatalf("RefreshToken = %q, want %q", got, want)
	}

	// No _token field => unchanged.
	if got := RefreshToken("growId=Akio&password=secret", "x"); got != "growId=Akio&password=secret" {
		t.Fatalf("RefreshToken without _token changed string: %q", got)
	}

	// Empty _token value is still replaced.
	if got := RefreshToken("_token=&growId=Akio", "abc"); got != "_token="+EncodeBase64("abc")+"&growId=Akio" {
		t.Fatalf("RefreshToken empty field = %q", got)
	}
}

func TestStripLoginReg(t *testing.T) {
	if got := StripLoginReg("_token=x&growId=a&reg=0"); got != "_token=x&growId=a" {
		t.Fatalf("StripLoginReg = %q", got)
	}
	if got := StripLoginReg("_token=x&growId=a&reg=1"); got != "_token=x&growId=a&reg=1" {
		t.Fatalf("StripLoginReg should preserve reg=1: %q", got)
	}
	if got := StripLoginReg("_token=x&reg=0&reg=0"); got != "_token=x&reg=0" {
		t.Fatalf("StripLoginReg should only strip first occurrence: %q", got)
	}
}

func TestStripRegisterReg(t *testing.T) {
	if got := StripRegisterReg("_token=x&growId=a&reg=1"); got != "_token=x&growId=a" {
		t.Fatalf("StripRegisterReg = %q", got)
	}
	if got := StripRegisterReg("_token=x&growId=a&reg=0"); got != "_token=x&growId=a&reg=0" {
		t.Fatalf("StripRegisterReg should preserve reg=0: %q", got)
	}
}

func TestTokenParams(t *testing.T) {
	values := TokenParams("_token=a%3Db&growId=Akio&password=p%40ss&reg=1")
	if values.Get("growId") != "Akio" || values.Get("password") != "p@ss" || values.Get("reg") != "1" || values.Get("_token") != "a=b" {
		t.Fatalf("unexpected params: %#v", values)
	}
}

func TestAttemptsLifecycle(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	a := NewAttemptsWithClock(func() time.Time { return now })

	if blocked, remaining := a.Check("1.2.3.4"); blocked || remaining != MaxAttempts {
		t.Fatalf("initial Check = (%v, %d)", blocked, remaining)
	}
	for i := 1; i <= MaxAttempts; i++ {
		remaining := a.RecordFailure("1.2.3.4")
		want := MaxAttempts - i
		if remaining != want {
			t.Fatalf("failure %d remaining = %d, want %d", i, remaining, want)
		}
	}
	if blocked, remaining := a.Check("1.2.3.4"); !blocked || remaining != 0 {
		t.Fatalf("after max failures Check = (%v, %d), want (true, 0)", blocked, remaining)
	}
	if remaining := a.RecordFailure("1.2.3.4"); remaining != 0 {
		t.Fatalf("RecordFailure while blocked = %d, want 0", remaining)
	}
	if blocked, _ := a.Check("other-ip"); blocked {
		t.Fatalf("other IP should not be blocked")
	}

	// Still blocked at 59 minutes.
	now = now.Add(59 * time.Minute)
	if blocked, _ := a.Check("1.2.3.4"); !blocked {
		t.Fatalf("should still be blocked at 59m")
	}

	// Unblocked after cooldown.
	now = now.Add(2 * time.Minute)
	if blocked, remaining := a.Check("1.2.3.4"); blocked || remaining != MaxAttempts {
		t.Fatalf("after cooldown Check = (%v, %d), want (false, %d)", blocked, remaining, MaxAttempts)
	}
	if remaining := a.RecordFailure("1.2.3.4"); remaining != MaxAttempts-1 {
		t.Fatalf("failure after cooldown remaining = %d, want %d", remaining, MaxAttempts-1)
	}

	// Reset clears the record.
	a.Reset("1.2.3.4")
	if blocked, remaining := a.Check("1.2.3.4"); blocked || remaining != MaxAttempts {
		t.Fatalf("after reset Check = (%v, %d)", blocked, remaining)
	}
}
