// `join` over Vec<Cow<str>> items borrows each item's str through Deref.
use std::borrow::Cow;

fn escape(s: &str) -> Cow<'_, str> {
    if s.contains(' ') {
        Cow::Owned(format!("{:?}", s))
    } else {
        Cow::Borrowed(s)
    }
}

fn main() {
    let vals = vec!["a b".to_string(), "c".to_string()];
    let parts: Vec<Cow<'_, str>> = vals.iter().map(|v| escape(v)).collect();
    println!("{}", parts.join(" "));
    let dvs = vals
        .iter()
        .map(|dv| Cow::Borrowed(dv.as_str()))
        .map(|dv: Cow<'_, str>| match escape(dv.as_ref()) {
            Cow::Borrowed(_) => dv,
            Cow::Owned(escaped) => Cow::Owned(escaped),
        })
        .collect::<Vec<_>>()
        .join(", ");
    let mut out = String::new();
    out.push_str(&format!("[default: {dvs}]"));
    println!("{}", out);
    let owned: Vec<String> = vec!["x".into(), "y".into()];
    println!("{}", owned.join("-"));
}
