fn main() {
    println!("{:?}", idna::domain_to_ascii("Bücher.example"));
    println!("{:?}", idna::domain_to_ascii("EXAMPLE.com"));
    let (u, r) = idna::domain_to_unicode("xn--bcher-kva.example");
    println!("{} {:?}", u, r);
    println!("{:?}", idna::domain_to_ascii("a\u{200d}b.com").is_err());
    println!("{:?}", idna::domain_to_ascii_strict("münchen.de"));
}
