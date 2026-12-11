// A user extension trait on OsStr rebuilding OsStrs from their encoded
// bytes (`Self::from_encoded_bytes_unchecked` inside `impl .. for OsStr`,
// clap_lex OsStrExt::split_once), plus OsStr::from_encoded_bytes_unchecked.
use std::ffi::OsStr;

trait OsStrExt {
    fn split_once(&self, needle: &str) -> Option<(&OsStr, &OsStr)>;
}

impl OsStrExt for OsStr {
    fn split_once(&self, needle: &str) -> Option<(&OsStr, &OsStr)> {
        let hay = self.as_encoded_bytes();
        let n = needle.len();
        let i = (0..=hay.len().checked_sub(n)?).find(|&i| &hay[i..i + n] == needle.as_bytes())?;
        let (first, rest) = hay.split_at(i);
        let second = &rest[n..];
        unsafe { Some((Self::from_encoded_bytes_unchecked(first), Self::from_encoded_bytes_unchecked(second))) }
    }
}

fn main() {
    let s = OsStr::new("--key=value=x");
    println!("{:?}", s.split_once("="));
    println!("{:?}", OsStr::new("flag").split_once("="));
    let b = OsStr::new("abc").as_encoded_bytes();
    println!("{:?}", unsafe { OsStr::from_encoded_bytes_unchecked(&b[1..]) });
}
