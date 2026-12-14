// `os.to_string_lossy()` is a Cow<str> also with nothing wanted: a later
// `match .. { Cow::Borrowed(_) => dv, Cow::Owned(e) => Cow::Owned(e) }`
// returns it (clap's default values reached through Deref to std OsStr).
use std::borrow::Cow;

struct OsStr {
    name: std::ffi::OsString,
}

impl std::ops::Deref for OsStr {
    type Target = std::ffi::OsStr;
    fn deref(&self) -> &std::ffi::OsStr {
        self.name.as_os_str()
    }
}

struct Escape<'s>(&'s str);

impl<'s> Escape<'s> {
    fn to_cow(&self) -> Cow<'s, str> {
        if self.0.contains(char::is_whitespace) {
            Cow::Owned(format!("{:?}", self.0))
        } else {
            Cow::Borrowed(self.0)
        }
    }
}

fn main() {
    let default_vals = vec![OsStr { name: "a b".into() }, OsStr { name: "c".into() }];
    let dvs = default_vals
        .iter()
        .map(|dv| dv.to_string_lossy())
        .map(|dv| match Escape(dv.as_ref()).to_cow() {
            Cow::Borrowed(_) => dv,
            Cow::Owned(escaped) => Cow::Owned(escaped),
        })
        .collect::<Vec<_>>()
        .join(" ");
    let mut spec_vals = Vec::new();
    spec_vals.push(format!("[default: {dvs}]"));
    println!("{}", spec_vals.join(" "));
    let p = std::path::Path::new("dir/file.rs");
    let lossy = p.to_string_lossy();
    println!("{} {}", lossy, lossy.len());
    let owned: String = p.to_string_lossy().into_owned();
    println!("{}", owned);
}
