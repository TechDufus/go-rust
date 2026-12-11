use icu_normalizer::{ComposingNormalizerBorrowed, DecomposingNormalizerBorrowed};

fn codes(s: &str) -> Vec<String> {
    s.chars().map(|c| format!("U+{:04X}", c as u32)).collect()
}

fn main() {
    let nfkc = ComposingNormalizerBorrowed::new_nfkc();
    let nfkd = DecomposingNormalizerBorrowed::new_nfkd();
    let nfd = DecomposingNormalizerBorrowed::new_nfd();
    let nfc = ComposingNormalizerBorrowed::new_nfc();
    let samples = [
        "\u{1E9B}\u{0323}",
        "\u{FB03}x",
        "\u{00C5}ngstr\u{00F6}m",
        "A\u{030A}\u{0323}",
        "\u{AC00}\u{11A8}",
        "\u{1100}\u{1161}\u{11A8}",
        "\u{2460}\u{33A1}\u{FF21}\u{FF11}",
        "\u{0958}",
        "\u{1F600}\u{00E9}",
        "Stra\u{00DF}e \u{2126}",
    ];
    for s in samples {
        println!("{:?}", codes(s));
        println!("  nfc  {:?}", codes(&nfc.normalize(s)));
        println!("  nfd  {:?}", codes(&nfd.normalize(s)));
        println!("  nfkc {:?}", codes(&nfkc.normalize(s)));
        println!("  nfkd {:?}", codes(&nfkd.normalize(s)));
        println!("  {} {} {}", nfc.is_normalized(s), nfd.is_normalized(s), nfkc.is_normalized(s));
    }
    let (head, tail) = nfc.split_normalized("abc\u{0301}def");
    println!("{:?} {:?}", head, tail);
    println!("{}", nfkc.normalize_utf8("\u{FB01}le".as_bytes()));
    println!("{}", nfd.is_normalized_utf8("caf\u{00E9}".as_bytes()));
    let iter: String = nfd.normalize_iter(" \u{1E0B}\u{0323}".chars()).collect();
    println!("{:?}", codes(&iter));
    let comp: String = nfc.normalize_iter("e\u{0301}\u{0323}".chars()).collect();
    println!("{:?}", codes(&comp));
    println!("{:?}", nfc.normalize_utf8(&[0x61, 0xff, 0x62]));
}
