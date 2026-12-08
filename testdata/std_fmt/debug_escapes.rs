// Debug of str, String and char escapes like char::escape_debug: control
// characters, quotes, backslashes, non-printable and grapheme-extending code
// points (also nested in containers); width does not pad Debug of str/char.
#[derive(Debug)]
struct Line {
    text: String,
    sep: char,
}

fn main() {
    println!("{:?}", "tab\there\nnl \"q\" 'a' back\\slash \0 \x07 \x7f");
    println!("{:?}", String::from("e\u{301} \u{200b} \u{feff} é ✓ 😀 \u{a0}"));
    for c in ['\n', '\'', '"', '\\', '\u{301}', 'é', '\u{1f}', ' ', '\u{e000}'] {
        print!("{:?} ", c);
    }
    println!();
    println!("{:?}", vec!["a\nb", "c\"d"]);
    println!("{:?}", Some(String::from("x\ty")));
    println!("{:?}", Line { text: "two\nlines".into(), sep: '\t' });
    println!("{:#?}", Line { text: "q\"".into(), sep: '\'' });
    println!("[{:>8?}] [{:<6?}] [{:^9?}]", "ab", 'c', "x\ny");
    let r: Result<String, String> = Ok("n=42\n".into());
    println!("{:?}", r);
}
