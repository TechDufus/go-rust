use regex::Regex;

fn main() {
    let re = Regex::new(r"(\d{4})-(\d{2})-(\d{2})").unwrap();
    let s = "dates: 2024-01-05 and 1999-12-31.";
    println!("{}", re.is_match(s));
    for c in re.captures_iter(s) {
        println!("{} {} {}", &c[1], &c[2], &c[3]);
    }
    println!("{}", re.replace_all(s, "$3/$2/$1"));
    let words = Regex::new(r"[a-z]+").unwrap();
    let v: Vec<&str> = words.find_iter("ab 12 cd-ef").map(|m| m.as_str()).collect();
    println!("{:?}", v);
    let named = Regex::new(r"(?P<key>\w+)=(?P<val>\w+)").unwrap();
    let c = named.captures("x=42").unwrap();
    println!("{} {}", &c["key"], &c["val"]);
    let sp: Vec<&str> = Regex::new(r"\s*,\s*").unwrap().split("a , b,c ,d").collect();
    println!("{:?}", sp);
    println!("{}", Regex::new(r"(").is_err());
}
