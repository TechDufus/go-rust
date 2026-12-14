// str's inherent split_once wins over a user OsStr extension trait of the
// same name (clap_lex::OsStrExt), which still serves OsStr receivers.
mod lex {
    use std::ffi::OsStr;

    pub trait OsStrExt {
        fn split_once(&self, needle: &'_ str) -> Option<(&OsStr, &OsStr)>;
        fn starts_with(&self, prefix: &str) -> bool;
    }

    impl OsStrExt for OsStr {
        fn split_once(&self, needle: &'_ str) -> Option<(&OsStr, &OsStr)> {
            let s = self.to_str()?;
            let (a, b) = s.split_once(needle)?;
            Some((OsStr::new(a), OsStr::new(b)))
        }
        fn starts_with(&self, prefix: &str) -> bool {
            self.to_str().map_or(false, |s| s.starts_with(prefix))
        }
    }
}

mod parser {
    use crate::lex::OsStrExt as _;
    use std::ffi::OsStr;

    pub fn kv(arg: &OsStr) -> Option<(&OsStr, &OsStr)> {
        if arg.starts_with("--") {
            arg.split_once("=")
        } else {
            None
        }
    }
}

mod help {
    pub fn tags(t: &str) -> Vec<String> {
        let mut out = Vec::new();
        for part in t.split('{').skip(1) {
            if let Some((tag, rest)) = part.split_once('}') {
                out.push(format!("{}|{}", tag, rest));
            }
            if part.starts_with("us") {
                out.push("usage".to_string());
            }
        }
        out
    }
}

fn main() {
    println!("{:?}", parser::kv(std::ffi::OsStr::new("--name=val")));
    println!("{:?}", parser::kv(std::ffi::OsStr::new("name=val")));
    println!("{:?}", help::tags("x{usage} y{all-args}z"));
}
