use form_urlencoded::{parse, Serializer};

fn main() {
    let encoded: String = Serializer::new(String::new())
        .append_pair("foo", "bar & baz")
        .append_pair("sausage", "bacon")
        .append_pair("sausage", "cheese")
        .append_key_only("empty")
        .finish();
    println!("encoded={}", encoded);

    let pairs: Vec<(String, String)> = parse(encoded.as_bytes())
        .into_owned()
        .collect();
    for (k, v) in &pairs {
        println!("pair: {} => {}", k, v);
    }

    let encoded2: String = Serializer::new(String::from("https://example.com?"))
        .extend_pairs([("a", "1+2=3"), ("unicode", "héllo 世界")])
        .finish();
    println!("encoded2={}", encoded2);
}
