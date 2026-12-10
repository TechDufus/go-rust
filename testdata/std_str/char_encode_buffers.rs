// `let mut buf = [0; 4]` typed by a later char::encode_utf8 / encode_utf16
// into it (regex-syntax push_char).
fn push_char(out: &mut Vec<u8>, ch: char) {
    let mut buf = [0; 4];
    let bytes = ch.encode_utf8(&mut buf).as_bytes();
    out.extend_from_slice(bytes);
}

fn units(ch: char) -> usize {
    let mut b = [0; 2];
    ch.encode_utf16(&mut b).len()
}

fn main() {
    let mut v = Vec::new();
    for c in ['a', 'é', '€', '😀'] {
        push_char(&mut v, c);
    }
    println!("{:?}", v);
    println!("{} {}", units('a'), units('😀'));
}
