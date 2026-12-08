// UTF-8 validation matches std: valid_up_to / error_len per the maximal
// subpart rule (surrogates, overlongs, truncated sequences), Utf8Error and
// FromUtf8Error Debug/Display, and from_utf8_lossy's replacement characters.
fn show(bytes: &[u8]) {
    match std::str::from_utf8(bytes) {
        Ok(s) => println!("ok {:?}", s),
        Err(e) => println!("{:?} | {} | {} {:?}", e, e, e.valid_up_to(), e.error_len()),
    }
    println!("  lossy {:?}", String::from_utf8_lossy(bytes));
}

fn main() {
    show(b"hello");
    show("héllo €𝄞".as_bytes());
    show(&[0xff, 0xfe]);
    show(&[b'a', 0x80]);
    show(&[b'a', 0xc3]);
    show(&[0xe2, 0x82]);
    show(&[0xe2, 0x82, b'x']);
    show(&[0xed, 0xa0, 0x80]);
    show(&[0xe0, 0x80, 0x80]);
    show(&[0xf0, 0x80, 0x80, 0x80]);
    show(&[0xf4, 0x90, 0x80, 0x80]);
    show(&[0xf0, 0x9f, 0x98, 0x80, 0xf0, 0x9f, 0x98]);
    show(&[0xc0, 0xaf, b'z']);
    match String::from_utf8(vec![b'o', b'k', 0xc3, 0x28]) {
        Ok(s) => println!("{}", s),
        Err(e) => {
            println!("{} | {:?}", e, e);
            println!("{:?}", e.utf8_error());
            println!("{:?}", e.into_bytes());
        }
    }
    println!("{:?}", String::from_utf8(vec![0xe2, 0x9c, 0x93]));
}
