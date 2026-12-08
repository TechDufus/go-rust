use icu_normalizer::{ComposingNormalizerBorrowed, DecomposingNormalizerBorrowed};

fn main() {
    let nfc = ComposingNormalizerBorrowed::new_nfc();
    let nfd = DecomposingNormalizerBorrowed::new_nfd();
    let nfkc = ComposingNormalizerBorrowed::new_nfkc();
    let s = "e\u{301}cole \u{212b} \u{fb01}";
    for t in [nfc.normalize(s), nfd.normalize(s), nfkc.normalize(s)] {
        println!("{} {:?}", t.chars().count(), t.chars().map(|c| c as u32).collect::<Vec<_>>());
    }
    println!("{}", nfc.is_normalized("\u{e9}"));
}
