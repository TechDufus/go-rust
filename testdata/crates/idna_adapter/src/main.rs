fn main() {
    let a = idna_adapter::Adapter::new();
    println!("{} {}", a.is_virama('\u{94d}'), a.is_virama('a'));
    println!("{} {}", a.is_mark('\u{301}'), a.is_mark('a'));
    println!("{} {}", a.bidi_class('a').is_ltr(), a.bidi_class('\u{5d0}').is_ltr());
    println!("{}", a.joining_type('\u{200d}').is_transparent());
    let out: String = a.map_normalize("E\u{301}x".chars()).collect();
    println!("{:?}", out);
}
