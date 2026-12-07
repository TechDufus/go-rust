package interp

import (
	"bytes"
	"strings"
	"testing"

	"github.com/TechDufus/go-rust/syntax"
)

func TestParseCfgSpecs(t *testing.T) {
	f, err := syntax.ParseCfgSpecs([]string{
		"foo",
		`feature="std"`,
		`feature="alloc"`,
		`key = "val=ue"`,
		"bare_val=plain",
		`empty=""`,
	})
	if err != nil {
		t.Fatalf("ParseCfgSpecs failed: %v", err)
	}
	if !f.HasKey("foo") || f.HasKey("bar") || f.HasKey("feature") || f.HasKey("empty") {
		t.Fatalf("unexpected Keys: %+v", f.Keys)
	}
	if !f.HasValue("feature", "std") || !f.HasValue("feature", "alloc") || f.HasValue("feature", "nope") {
		t.Fatalf("unexpected feature values: %+v", f.Values["feature"])
	}
	if !f.HasValue("key", "val=ue") {
		t.Fatalf("expected key=val=ue, got %+v", f.Values["key"])
	}
	if !f.HasValue("bare_val", "plain") {
		t.Fatalf("expected bare_val=plain, got %+v", f.Values["bare_val"])
	}
	if !f.HasValue("empty", "") {
		t.Fatalf("expected empty=\"\", got %+v", f.Values["empty"])
	}
	if f.HasValue("foo", "") {
		t.Fatalf("bare key foo must not match foo=\"\"")
	}

	for _, bad := range []string{"", "   ", "=val", "123", "foo bar", `feature="unterminated`} {
		if _, err := syntax.ParseCfgSpecs([]string{bad}); err == nil {
			t.Errorf("expected error for invalid spec %q, got nil", bad)
		}
	}
}

func TestRunWithCfg(t *testing.T) {
	src := `
#[cfg(foo)]
fn has_foo() -> &'static str { "yes_foo" }
#[cfg(not(foo))]
fn has_foo() -> &'static str { "no_foo" }

#[cfg(feature = "std")]
fn has_std() -> bool { true }
#[cfg(not(feature = "std"))]
fn has_std() -> bool { false }

#[cfg(all(feature = "std", feature = "alloc"))]
fn both() -> &'static str { "both" }
#[cfg(not(all(feature = "std", feature = "alloc")))]
fn both() -> &'static str { "not_both" }

#[cfg_attr(feature = "extra", allow(dead_code))]
fn extra_helper() {}

fn main() {
    println!("foo={} std={} both={}", has_foo(), has_std(), both());
    println!(
        "macros: foo={} std={} alloc={} any={}",
        cfg!(foo),
        cfg!(feature = "std"),
        cfg!(feature = "alloc"),
        cfg!(any(foo, feature = "alloc")),
    );
}
`
	cases := []struct {
		name string
		cfgs []string
		want string
	}{
		{
			name: "no_cfg",
			cfgs: nil,
			want: "foo=no_foo std=false both=not_both\nmacros: foo=false std=false alloc=false any=false\n",
		},
		{
			name: "bare_key",
			cfgs: []string{"foo"},
			want: "foo=yes_foo std=false both=not_both\nmacros: foo=true std=false alloc=false any=true\n",
		},
		{
			name: "single_feature",
			cfgs: []string{`feature="std"`},
			want: "foo=no_foo std=true both=not_both\nmacros: foo=false std=true alloc=false any=false\n",
		},
		{
			name: "repeatable_features_and_bare",
			cfgs: []string{"foo", `feature="std"`, `feature="alloc"`, `feature="extra"`},
			want: "foo=yes_foo std=true both=both\nmacros: foo=true std=true alloc=true any=true\n",
		},
		{
			name: "restored_after_previous_run",
			cfgs: nil,
			want: "foo=no_foo std=false both=not_both\nmacros: foo=false std=false alloc=false any=false\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := RunWithCfg("cfg_test.rs", src, syntax.Edition2021, tc.cfgs, nil, nil, &out, &errOut)
			if code != 0 {
				t.Fatalf("exit code %d, want 0; stderr:\n%s", code, errOut.String())
			}
			if out.String() != tc.want {
				t.Fatalf("stdout mismatch\n--- got ---\n%s\n--- want ---\n%s", out.String(), tc.want)
			}
		})
	}
}

func TestCheckWithOptionsCfg(t *testing.T) {
	src := `
#[cfg(feature = "enabled")]
pub fn target() -> i32 { 42 }

pub fn call_target() -> i32 {
    target()
}
`
	// Without --cfg feature="enabled", target() is unresolved (E0425).
	var errOut bytes.Buffer
	code := CheckWithOptions("lib.rs", src, syntax.Edition2021, CheckOptions{
		CrateType: "lib",
	}, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "E0425") {
		t.Fatalf("without cfg: code=%d stderr=%s", code, errOut.String())
	}

	// With --cfg feature="enabled", check succeeds.
	errOut.Reset()
	code = CheckWithOptions("lib.rs", src, syntax.Edition2021, CheckOptions{
		CrateType: "lib",
		Cfg:       []string{`feature="enabled"`},
	}, &errOut)
	if code != 0 {
		t.Fatalf("with cfg: code=%d stderr=%s", code, errOut.String())
	}

	// Invalid --cfg spec fails cleanly.
	errOut.Reset()
	code = CheckWithOptions("lib.rs", src, syntax.Edition2021, CheckOptions{
		CrateType: "lib",
		Cfg:       []string{`=bad`},
	}, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "invalid --cfg") {
		t.Fatalf("invalid cfg: code=%d stderr=%s", code, errOut.String())
	}
}

func TestCfgAttrExpansionWithCfg(t *testing.T) {
	// Verify #[cfg_attr(feature = "dbg", derive(Debug))] expands when --cfg feature="dbg" is active.
	src := `
#[cfg_attr(feature = "dbg", derive(Debug))]
struct S(i32);

#[cfg(feature = "dbg")]
fn show(s: S) {
    println!("{:?}", s);
}

#[cfg(not(feature = "dbg"))]
fn show(s: S) {
    println!("plain({})", s.0);
}

fn main() {
    show(S(7));
}
`
	var out, errOut bytes.Buffer
	code := RunWithCfg("cfg_attr.rs", src, syntax.Edition2021, []string{`feature="dbg"`}, nil, nil, &out, &errOut)
	if code != 0 || out.String() != "S(7)\n" {
		t.Fatalf("with dbg: code=%d out=%q err=%s", code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	code = RunWithCfg("cfg_attr.rs", src, syntax.Edition2021, nil, nil, nil, &out, &errOut)
	if code != 0 || out.String() != "plain(7)\n" {
		t.Fatalf("without dbg: code=%d out=%q err=%s", code, out.String(), errOut.String())
	}
}
