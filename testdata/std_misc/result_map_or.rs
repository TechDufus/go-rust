// Result::map_or (regex-automata over str::from_utf8), map_or_else on Result
// with the error closure, and Option::map_or.
fn first_byte_is(bytes: &[u8], c: char) -> bool {
    core::str::from_utf8(bytes).map_or(false, |s| s.starts_with(c))
}

fn main() {
    println!("{} {} {}", first_byte_is(b"abc", 'a'), first_byte_is(b"abc", 'b'), first_byte_is(&[0xff, 0x61], 'a'));
    let r: Result<u32, String> = Ok(4);
    let e: Result<u32, String> = Err("no".to_string());
    println!("{} {}", r.clone().map_or(0, |v| v * 2), e.clone().map_or(7, |v| v * 2));
    println!("{} {}", r.map_or_else(|e| e.len() as u32, |v| v + 1), e.map_or_else(|e| e.len() as u32, |v| v + 1));
    let o: Option<&str> = Some("hey");
    println!("{}", o.map_or(0, |s| s.len()));
}
