// `String + if c { "" } else { "~" }`: the right operand of String + is
// &str, so the arms are &str literals (regex-syntax style probe code).
fn main() {
    for exact in [true, false] {
        let s = String::from("ab") + if exact { "" } else { "~" };
        let t = String::from("x") + match exact { true => "!", false => "?" };
        println!("{} {}", s, t);
    }
}
