// icu_locale_core's subtag parsers: locals declared untyped (`let mut k = None;`,
// `let mut v = Small::new();`) and typed by later uses through `if let Ok(k) =
// Key::try_from_utf8(s)`, `Some(Key::try_from_utf8(s)?)`, and match arms such as
// `Ok(Some(t)) => v.push(t)`, plus `collect::<Result<Small<_>, _>>()` into a
// user FromIterator type.

mod transform {
    #![allow(dead_code)]
    #[derive(Debug, Clone, Copy, PartialEq)]
    struct Key(u8);
    #[derive(Debug, Clone, Copy, PartialEq)]
    struct Sub(u8);
    #[derive(Debug, PartialEq)]
    enum ParseError {
        Bad,
    }

    impl Key {
        fn try_from_utf8(s: &str) -> Result<Self, ParseError> {
            if s.len() == 2 && s.as_bytes()[1].is_ascii_digit() {
                Ok(Key(s.as_bytes()[0]))
            } else {
                Err(ParseError::Bad)
            }
        }
    }

    impl Sub {
        fn parse(s: &str) -> Result<Option<Self>, ParseError> {
            match s.len() {
                0 => Ok(None),
                3..=8 => Ok(Some(Sub(s.len() as u8))),
                _ => Err(ParseError::Bad),
            }
        }
        fn strict(s: &str) -> Result<Self, ParseError> {
            Sub::parse(s)?.ok_or(ParseError::Bad)
        }
    }

    #[derive(Debug)]
    struct Small<T>(Vec<T>);

    impl<T> Small<T> {
        const fn new() -> Self {
            Small(Vec::new())
        }
        fn push(&mut self, t: T) {
            self.0.push(t);
        }
    }

    impl<T> FromIterator<T> for Small<T> {
        fn from_iter<I: IntoIterator<Item = T>>(iter: I) -> Self {
            Small(iter.into_iter().collect())
        }
    }

    fn parse(parts: &[&str]) -> Result<Vec<(Key, Vec<Sub>)>, ParseError> {
        let mut out = Vec::new();
        let mut current_key = None;
        let mut current_vals = Small::new();
        for s in parts {
            if let Some(k) = current_key {
                if let Ok(val) = Sub::parse(s) {
                    if let Some(val) = val {
                        current_vals.push(val);
                    }
                } else {
                    out.push((k, current_vals.0));
                    current_key = None;
                    current_vals = Small::new();
                    continue;
                }
            } else if let Ok(k) = Key::try_from_utf8(s) {
                current_key = Some(k);
            } else {
                return Err(ParseError::Bad);
            }
        }
        if let Some(k) = current_key {
            out.push((k, current_vals.0));
        }
        Ok(out)
    }

    fn private(parts: &[&str]) -> Result<Small<Sub>, ParseError> {
        let keys = parts.iter().map(|s| Sub::strict(s)).collect::<Result<Small<_>, _>>()?;
        Ok(keys)
    }

    pub fn run() {
        println!("{:?}", parse(&["a1", "abc", "abcd", "b2", "xyzzy"]));
        println!("{:?}", parse(&["zz"]));
        println!("{:?}", private(&["abc", "defg"]));
        println!("{:?}", private(&["abc", "x"]));
    }
}

mod keywords {
    #![allow(dead_code)]
    #[derive(Debug, Clone, Copy, PartialEq)]
    struct Key(u8);
    #[derive(Debug, Clone, Copy, PartialEq)]
    struct Sub(u8);
    #[derive(Debug, PartialEq)]
    enum ParseError {
        Bad,
    }

    impl Key {
        fn try_from_utf8(s: &str) -> Result<Self, ParseError> {
            if s.len() == 2 { Ok(Key(s.as_bytes()[0])) } else { Err(ParseError::Bad) }
        }
    }

    impl Sub {
        fn parse(s: &str) -> Result<Option<Self>, ParseError> {
            match s.len() {
                0 => Ok(None),
                3..=8 => Ok(Some(Sub(s.len() as u8))),
                _ => Err(ParseError::Bad),
            }
        }
    }

    #[derive(Debug)]
    struct Small<T>(Vec<T>);
    impl<T> Small<T> {
        const fn new() -> Self {
            Small(Vec::new())
        }
        fn push(&mut self, t: T) {
            self.0.push(t);
        }
    }

    fn keywords(parts: &[&str]) -> Result<Vec<(Key, Vec<Sub>)>, ParseError> {
        let mut out = Vec::new();
        let mut current_keyword = None;
        let mut current_value = Small::new();
        for s in parts {
            if s.len() == 2 {
                if let Some(kw) = current_keyword.take() {
                    out.push((kw, current_value.0));
                    current_value = Small::new();
                }
                current_keyword = Some(Key::try_from_utf8(s)?);
            } else if current_keyword.is_some() {
                match Sub::parse(s) {
                    Ok(Some(t)) => current_value.push(t),
                    Ok(None) => {}
                    Err(_) => break,
                }
            } else {
                break;
            }
        }
        if let Some(kw) = current_keyword.take() {
            out.push((kw, current_value.0));
        }
        Ok(out)
    }

    pub fn run() {
        println!("{:?}", keywords(&["ca", "abc", "nu", "abcd", "xyz"]));
        println!("{:?}", keywords(&["x"]));
    }
}

fn main() {
    transform::run();
    keywords::run();
}
