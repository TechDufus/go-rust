fn main() {
    let mut counts = [0u32; 12];
    for b in 0u8..=255 {
        let flags = [
            b.is_ascii(),
            b.is_ascii_alphabetic(),
            b.is_ascii_digit(),
            b.is_ascii_hexdigit(),
            b.is_ascii_alphanumeric(),
            b.is_ascii_uppercase(),
            b.is_ascii_lowercase(),
            b.is_ascii_punctuation(),
            b.is_ascii_graphic(),
            b.is_ascii_whitespace(),
            b.is_ascii_control(),
            b.eq_ignore_ascii_case(&b'A'),
        ];
        for (i, f) in flags.iter().enumerate() {
            if *f {
                counts[i] += 1;
            }
        }
    }
    println!("{:?}", counts);
    for b in [b'a', b'Z', b'0', b' ', b'\n', b'~', 0x7f, 0xe9, 0] {
        println!(
            "{} {:?} {:?} {} {}",
            b,
            b.to_ascii_uppercase() as char,
            b.to_ascii_lowercase() as char,
            b.is_ascii_graphic(),
            b as char
        );
    }
    let mut x = b'q';
    x.make_ascii_uppercase();
    println!("{}", x as char);
    x.make_ascii_lowercase();
    println!("{}", x as char);
    println!("{}", u8::is_ascii_digit(&b'7'));
    println!("{:?}", "h3ll0".bytes().filter(u8::is_ascii_digit).collect::<Vec<u8>>());
    println!("{:?}", "Hello".bytes().map(|b| b.to_ascii_lowercase()).collect::<Vec<u8>>());
    println!("{}", String::from_utf8("shout".bytes().map(|b| b.to_ascii_uppercase()).collect()).unwrap());
    println!("{}", b"abc".iter().map(|&b| (b - b'a' + 1) as u32).sum::<u32>());
    println!("{}", (b'a' + 25) as char);
    println!("{}", (b'0' + 7) as char);
    println!("{:?}", b"hi\n");
    println!("{:?}", "hi".as_bytes() == b"hi");
    println!("{}", b'a'.is_ascii_lowercase() && !b'a'.is_ascii_uppercase());
    println!("{:?} {:?}", 200u8.checked_add(100), 200u8.wrapping_add(100));
    println!("{}", 0xffu8 as i8);
    println!("{:08b} {:#04x} {:o}", 0b1010u8, 7u8, 64u8);
    println!("{}", u8::MAX.to_string().len());
}
