use std::convert::TryFrom;

fn main() {
    for c in ['a', 'Z', '5', ' ', '\n', 'é', 'Σ', 'ß', '中', '٣', 'Ⅷ', '½', '_', '!', '\u{0}', '\u{7f}', '€', 'ǅ'] {
        println!(
            "{:?}: alpha={} num={} alnum={} ws={} up={} low={} ctrl={} ascii={} adig={} apunct={} agraph={} aws={} actrl={} len={}",
            c,
            c.is_alphabetic(),
            c.is_numeric(),
            c.is_alphanumeric(),
            c.is_whitespace(),
            c.is_uppercase(),
            c.is_lowercase(),
            c.is_control(),
            c.is_ascii(),
            c.is_ascii_digit(),
            c.is_ascii_punctuation(),
            c.is_ascii_graphic(),
            c.is_ascii_whitespace(),
            c.is_ascii_control(),
            c.len_utf8()
        );
    }
    println!("{} {} {}", 'a'.is_ascii_alphabetic(), 'a'.is_ascii_alphanumeric(), 'g'.is_ascii_hexdigit());
    println!("{} {} {}", 'F'.is_ascii_hexdigit(), 'A'.is_ascii_uppercase(), 'a'.is_ascii_lowercase());
    println!("{} {}", '\u{b}'.is_whitespace(), '\u{b}'.is_ascii_whitespace());
    println!("{} {}", '\u{c}'.is_ascii_whitespace(), '\u{85}'.is_whitespace());

    for c in ['0', '7', '9', 'a', 'f', 'z', 'Z', 'g', '-', 'é'] {
        println!("{:?}: {:?} {:?} {:?} {} {}", c, c.to_digit(10), c.to_digit(16), c.to_digit(36), c.is_digit(8), c.is_digit(2));
    }
    for (n, r) in [(0, 10), (9, 10), (10, 10), (10, 16), (15, 16), (35, 36), (36, 36), (0, 2), (2, 2)] {
        println!("{} {} -> {:?}", n, r, char::from_digit(n, r));
    }
    println!("{:?} {:?} {:?}", char::from_u32(0x41), char::from_u32(0xD800), char::from_u32(0x110000));
    println!("{:?} {:?}", char::from_u32(0x1F600), char::from_u32(0xE000));
    println!("{:?}", std::char::from_u32(0x263A));
    println!("{} {}", char::from(65u8), char::from(0xe9u8));
    println!("{:?} {:?}", char::try_from(0x41u32), char::try_from(0xD800u32));
    println!("{:?}", u32::from('A'));
    println!("{:?}", u32::from('€'));
    println!("{:?}", u64::from('€'));
    println!("{} {}", 'a' as u32, 97u8 as char);
    println!("{}", ('a' as u8 + 3) as char);
    println!("{} {}", char::MAX as u32, char::MAX.len_utf8());
    println!("{:?}", char::REPLACEMENT_CHARACTER);

    println!("{} {} {}", 'a'.to_ascii_uppercase(), 'Z'.to_ascii_lowercase(), 'é'.to_ascii_uppercase());
    println!("{} {}", 'a'.eq_ignore_ascii_case(&'A'), 'a'.eq_ignore_ascii_case(&'b'));
    println!("{}", 'a'.to_uppercase());
    println!("{}", 'ß'.to_uppercase());
    println!("{}", 'İ'.to_lowercase());
    println!("{}", 'Σ'.to_lowercase());
    println!("{}", 'ǆ'.to_uppercase());
    println!("{:?}", 'ß'.to_uppercase().collect::<Vec<char>>());
    println!("{:?}", 'ß'.to_uppercase().count());
    println!("{:?}", 'x'.to_uppercase().next());
    println!("{}", 'ﬁ'.to_uppercase().collect::<String>());
    println!("{}", 'a'.to_uppercase().to_string());
    println!("{:?}", 'é'.to_uppercase().to_string());
    println!("{} {}", 'é'.len_utf8(), '😀'.len_utf8());
    println!("{} {}", 'é'.len_utf16(), '😀'.len_utf16());
    let mut buf = [0u8; 4];
    let enc = '€'.encode_utf8(&mut buf);
    println!("{} {}", enc, enc.len());
    println!("{:?}", buf);

    println!("{}", '\n'.escape_default());
    println!("{}", '\''.escape_default());
    println!("{}", 'é'.escape_default());
    println!("{}", '😀'.escape_unicode());
    println!("{}", '"'.escape_debug());
    println!("{}", '\t'.escape_debug());
    println!("{}", 'a'.escape_debug());
    println!("{:?} {:?} {:?} {:?}", '\n', '\'', '"', '\\');
    println!("{:?} {:?} {:?}", '\0', '\u{7f}', '\u{200b}');
    println!("{:?} {:?}", 'é', '😀');

    let mut c = 'a';
    c.make_ascii_uppercase();
    println!("{}", c);
    println!("{}", ['a', 'b', 'c'].iter().collect::<String>());
    println!("{}", "hello".chars().map(|c| ((c as u8 - b'a' + 13) % 26 + b'a') as char).collect::<String>());
    println!("{}", 'a' < 'b' && 'Z' < 'a' && 'é' > 'z');
    println!("{:?}", 'a'.max('c'));
    println!("{:?}", 'x'.cmp(&'y'));
    println!("{}", 'a'.to_string() + "b");
    println!("{}", format!("{:>3}|{:<3}|{:^3}", 'x', 'y', 'z'));
    println!("{:?}", "a1b2".chars().filter(char::is_ascii_digit).collect::<String>());
    println!("{:?}", "a1b2".chars().filter(|c| c.is_alphabetic()).collect::<String>());
    println!("{}", "Hello World".chars().filter(|c| c.is_uppercase()).count());
    println!("{:?}", "abc".chars().map(|c| c as u32).sum::<u32>());
}
