use version_check::{Channel, Version};

fn main() {
    let v = Version::parse("1.65.0").unwrap();
    println!("{} {:?}", v, v.to_mmp());
    println!("{} {}", v.at_least("1.60.0"), v.at_most("1.50"));
    println!("{}", Version::parse("1.65.0-nightly").is_some());
    let c = Channel::parse("1.70.0-beta.2").unwrap();
    println!("{} {}", c.is_beta(), c.supports_features());
    println!("{:?}", Version::parse("x.y").is_none());
}
