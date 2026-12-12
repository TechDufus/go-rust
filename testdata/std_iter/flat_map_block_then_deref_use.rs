// flat_map over a block closure collecting `Vec<String>`, then
// `lines.last().map(|s| is_blank(s))` with `is_blank(&str)`: the element is
// String (the collect fixes it), the &String -> &str use only coerces.
fn is_blank(s: &str) -> bool {
    s.trim().is_empty()
}

fn extract(docs: &[String]) -> Vec<String> {
    let mut lines: Vec<_> = docs
        .iter()
        .filter(|d| !d.starts_with('#'))
        .map(|d| d.clone())
        .skip_while(|s| is_blank(s))
        .flat_map(|s| {
            let lines = s
                .split('\n')
                .map(|s| {
                    let s = s.strip_prefix(' ').unwrap_or(s);
                    s.to_owned()
                })
                .collect::<Vec<_>>();
            lines
        })
        .collect();
    while let Some(true) = lines.last().map(|s| is_blank(s)) {
        lines.pop();
    }
    lines
}

fn main() {
    let docs = vec![" ".to_string(), "# x".to_string(), " a\n b".to_string(), "c".to_string(), " ".to_string()];
    println!("{:?}", extract(&docs));
}
