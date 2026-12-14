package linkbus

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const example = "https://example.com/a%2Fb?x=a%20b&n=1#part"

type fixture struct {
	rows                                                map[string]string
	cached                                              map[string]string
	collisions, attempts, reads, lookups, writeFailures int
	dbDown, redisDown, writeError                       bool
	lastOutcome                                         string
}

func fresh(t *testing.T, anyHTTP bool) (*Service, *fixture) {
	t.Helper()
	f := &fixture{rows: map[string]string{}, cached: map[string]string{}}
	policy, err := NewPolicy(anyHTTP, []string{"https://EXAMPLE.com", "http://localhost:8081"})
	if err != nil {
		t.Fatal(err)
	}
	return New(f, f, policy, f), f
}

func (f *fixture) Ready(context.Context) error {
	if f.dbDown {
		return errors.New("offline")
	}
	return nil
}
func (f *fixture) Create(ctx context.Context, code, raw string) error {
	f.attempts++
	if f.attempts <= f.collisions {
		return ErrCollision
	}
	if err := f.Ready(ctx); err != nil {
		return err
	}
	f.rows[code] = raw
	return nil
}
func (f *fixture) Lookup(ctx context.Context, code string) (string, error) {
	if err := f.Ready(ctx); err != nil {
		return "", err
	}
	value, ok := f.rows[code]
	if !ok {
		return "", ErrNotFound
	}
	return value, nil
}
func (f *fixture) Get(_ context.Context, code string) (string, bool, error) {
	f.lookups++
	if f.redisDown {
		return "", false, errors.New("offline")
	}
	v, ok := f.cached[code]
	return v, ok, nil
}
func (f *fixture) Set(_ context.Context, code, raw string) error {
	if f.writeError || f.redisDown {
		return errors.New("offline")
	}
	f.cached[code] = raw
	return nil
}
func (f *fixture) DatabaseRead()                    { f.reads++ }
func (f *fixture) CacheWriteFailed(context.Context) { f.writeFailures++ }
func (f *fixture) CacheLookup(outcome string)       { f.lastOutcome = outcome }

func TestEncodeCode(t *testing.T) {
	entropy := [9]byte{251, 255, 0, 1, 2, 3, 4, 5, 6}
	if got := encodeCode(entropy); got != "-_8AAQIDBAUG" {
		t.Fatalf("encoded code = %q", got)
	}
}

func TestCaseSensitiveAndLegacyCodes(t *testing.T) {
	s, f := fresh(t, false)
	f.rows["Az09_-bCde12"] = "https://example.com/mixed"
	f.rows["az09_-bCde12"] = "https://example.com/other"
	f.rows["abcdef012345"] = "https://example.com/legacy"
	for code, want := range f.rows {
		for _, source := range []string{"postgres", "redis"} {
			got, from, err := s.Resolve(t.Context(), code)
			if err != nil || got != want || from != source {
				t.Fatalf("resolve %q = %q, %q, %v", code, got, from, err)
			}
		}
	}
}

func TestCreateAndResolve(t *testing.T) {
	for _, anyHTTP := range []bool{false, true} {
		s, f := fresh(t, anyHTTP)
		want := example
		if anyHTTP {
			want = "https://different.invalid/a%2Fb?test=1#hi"
		}
		code, err := s.Create(t.Context(), want)
		if err != nil || !validCode.MatchString(code) {
			t.Fatal(code, err)
		}
		for _, source := range []string{"postgres", "redis"} {
			url, got, err := s.Resolve(t.Context(), code)
			if err != nil || url != want || got != source {
				t.Fatalf("resolve = %q, %q, %v", url, got, err)
			}
		}
		if f.reads != 1 || f.lastOutcome != "hit" {
			t.Fatal("warm lookup must skip the database")
		}
	}
}

func TestOriginPolicy(t *testing.T) {
	s, f := fresh(t, false)
	for _, raw := range []string{"https://example.com:443/path", "https://EXAMPLE.com", "http://localhost:8081/demo/", example} {
		if _, err := s.Create(t.Context(), raw); err != nil {
			t.Fatalf("rejected %q", raw)
		}
	}
	attempts := f.attempts
	for _, raw := range []string{"http://example.com", "https://example.com:444", "https://example.com.other", "http://localhost:8082", "http://localhost:8081.evil.test/", "https://example.com@evil.invalid"} {
		if _, err := s.Create(t.Context(), raw); err != ErrInvalidURL {
			t.Errorf("accepted %q", raw)
		}
	}
	if f.attempts != attempts {
		t.Fatal("invalid input reached storage")
	}
}

func TestUnsafeDestinationsAndLength(t *testing.T) {
	s, f := fresh(t, true)
	prefix := "https://example.com/"
	limit := prefix + strings.Repeat("a", 2048-len(prefix))
	for _, raw := range []string{"", "javascript:alert(1)", "data:text/plain,a", "file:///etc/hosts", "//example.com", "http://", "https://user:password@example.com/", "https://example.com/\r\nX-Test: 1", "http://example.com\\@evil.invalid", "https://example.com:bad", "https://example.com:0", "https://example.com:65536", "https://example.com:", "https://example.com/a b", "https://example.com/é", limit + "z"} {
		if _, err := s.Create(t.Context(), raw); err != ErrInvalidURL {
			t.Errorf("accepted %q", raw)
		}
	}
	if f.attempts != 0 {
		t.Fatal("unsafe URL reached database")
	}
	if _, err := s.Create(t.Context(), limit); err != nil {
		t.Fatal("2048 bytes should fit")
	}
}

func TestRecheckPolicyOnBothSources(t *testing.T) {
	const code = "abcdef012345"
	for _, anyHTTP := range []bool{false, true} {
		s, f := fresh(t, anyHTTP)
		disallowed := "https://former.example/"
		if anyHTTP {
			disallowed = "javascript:alert(1)"
		}
		f.rows[code] = disallowed
		for _, cached := range []bool{false, true} {
			if cached {
				f.cached[code] = disallowed
			}
			raw, _, err := s.Resolve(t.Context(), code)
			if err != ErrForbidden || raw != "" {
				t.Fatal("exposed disallowed link")
			}
		}
		if f.reads != 1 {
			t.Fatal("expected one database read")
		}
	}
}

func TestOutagesAndRecovery(t *testing.T) {
	s, f := fresh(t, false)
	existing, err := s.Create(t.Context(), example)
	if err != nil {
		t.Fatal(err)
	}
	check := func(code, want string) {
		t.Helper()
		raw, source, err := s.Resolve(t.Context(), code)
		if err != nil || raw != example || source != want {
			t.Fatal(source, err)
		}
	}
	check(existing, "postgres")
	f.redisDown = true
	newCode, err := s.Create(t.Context(), example)
	if err != nil {
		t.Fatal(err)
	}
	check(existing, "postgres")
	check(newCode, "postgres")
	if f.lastOutcome != "unavailable" || s.Ready(t.Context()) != nil {
		t.Fatal("unexpected cache failure behavior")
	}
	f.redisDown = false
	check(newCode, "postgres")
	check(newCode, "redis")
	f.dbDown = true
	if s.Ready(t.Context()) != ErrUnavailable {
		t.Fatal("ready without storage")
	}
	if _, err := s.Create(t.Context(), example); err != ErrUnavailable {
		t.Fatal("write with database offline")
	}
	if _, _, err := s.Resolve(t.Context(), "aaaaaaaaaaaa"); err != ErrUnavailable {
		t.Fatal("uncached read with database offline")
	}
}

func TestCacheWriteFailure(t *testing.T) {
	s, f := fresh(t, false)
	f.writeError = true
	code, err := s.Create(t.Context(), example)
	if err != nil {
		t.Fatal(err)
	}
	raw, source, err := s.Resolve(t.Context(), code)
	if raw != example || source != "postgres" || err != nil || f.writeFailures != 1 {
		t.Fatal("cache failure affected redirect or was not recorded")
	}
}

func TestInvalidCodeSkipsStorage(t *testing.T) {
	s, f := fresh(t, false)
	for _, code := range []string{"not-a-code", "' OR 1=1--", "0123456789a", "0123456789abc", "0123456789a+", "0123456789a/", "0123456789a=", "0123456789a."} {
		if _, _, err := s.Resolve(t.Context(), code); err != ErrNotFound {
			t.Fatal(code)
		}
	}
	if f.lookups != 0 || f.reads != 0 {
		t.Fatal("invalid code reached storage")
	}
	if _, _, err := s.Resolve(t.Context(), "123456789abc"); err != ErrNotFound || f.reads != 1 {
		t.Fatal("unexpected result for absent code")
	}
}

func TestBoundedCollisions(t *testing.T) {
	for _, n := range []int{2, 3} {
		s, f := fresh(t, false)
		f.collisions = n
		code, err := s.Create(t.Context(), example)
		if f.attempts != 3 || (n == 2 && (err != nil || !validCode.MatchString(code))) || (n == 3 && err != ErrCollision) {
			t.Fatal(n, code, err)
		}
	}
}
