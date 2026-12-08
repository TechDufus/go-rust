use percent_encoding::{utf8_percent_encode, percent_decode_str, NON_ALPHANUMERIC, CONTROLS, AsciiSet};

const FRAGMENT: &AsciiSet = &CONTROLS.add(b' ').add(b'"').add(b'<').add(b'>').add(b'`');

fn main() {
    let enc1 = utf8_percent_encode("foo bar? <baz> \"qux\"!", NON_ALPHANUMERIC).to_string();
    println!("enc1={}", enc1);
    let dec1 = percent_decode_str(&enc1).decode_utf8().unwrap();
    println!("dec1={}", dec1);
    let enc2 = utf8_percent_encode("hello <world> `go-rust`", FRAGMENT).to_string();
    println!("enc2={}", enc2);
    let dec2 = percent_decode_str("a%20b%2Fc%3Dd").decode_utf8().unwrap();
    println!("dec2={}", dec2);
}
