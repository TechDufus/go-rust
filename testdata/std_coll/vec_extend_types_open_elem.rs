// `let mut v = Vec::new(); v.extend(it)` where only the extending iterator
// (a Map closure producing String) fixes the element (clap's spec_vals), and
// `Vec<Cow<str>>::join` of escaped default values.
use std::borrow::Cow;

struct Arg {
    short_aliases: Vec<(char, bool)>,
    aliases: Vec<(String, bool)>,
    default_vals: Vec<String>,
}

fn escape(s: &str) -> Cow<'_, str> {
    if s.contains(' ') {
        Cow::Owned(format!("{:?}", s))
    } else {
        Cow::Borrowed(s)
    }
}

fn spec_vals(a: &Arg) -> String {
    let val_sep = String::from(", ");
    let mut spec_vals = Vec::new();
    if !a.default_vals.is_empty() {
        let dvs = a
            .default_vals
            .iter()
            .map(|dv| Cow::Borrowed(dv.as_str()))
            .map(|dv: Cow<'_, str>| match escape(dv.as_ref()) {
                Cow::Borrowed(_) => dv,
                Cow::Owned(escaped) => Cow::Owned(escaped),
            })
            .collect::<Vec<_>>()
            .join(" ");
        spec_vals.push(format!("[default: {dvs}]"));
    }
    let mut als = Vec::new();
    let short_als = a
        .short_aliases
        .iter()
        .filter(|&als| als.1)
        .map(|als| format!("-{}", als.0));
    als.extend(short_als);
    let long_als = a
        .aliases
        .iter()
        .filter(|&als| als.1)
        .map(|als| format!("--{}", als.0));
    als.extend(long_als);
    if !als.is_empty() {
        let als = als.join(&val_sep);
        spec_vals.push(format!("[aliases: {als}]"));
    }
    let prefix = String::from(" ");
    let mut out = String::new();
    for (i, s) in spec_vals.iter().enumerate() {
        if i == 0 {
            out.push_str(&prefix);
        }
        out.push_str(s);
    }
    out
}

fn main() {
    let a = Arg {
        short_aliases: vec![('x', true), ('y', false)],
        aliases: vec![("ex".into(), true), ("hidden".into(), false), ("why".into(), true)],
        default_vals: vec!["a b".into(), "c".into()],
    };
    println!("{:?}", spec_vals(&a));
    let b = Arg { short_aliases: vec![], aliases: vec![], default_vals: vec![] };
    println!("{:?}", spec_vals(&b));
}
