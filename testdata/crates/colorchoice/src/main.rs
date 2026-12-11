use colorchoice::ColorChoice;

fn main() {
    println!("{:?}", ColorChoice::global());
    println!("{:?} {:?} {:?}", ColorChoice::Auto, ColorChoice::Always, ColorChoice::Never);
    println!("{}", ColorChoice::default() == ColorChoice::Auto);
    ColorChoice::Never.write_global();
    println!("{:?}", ColorChoice::global());
    ColorChoice::Always.write_global();
    println!("{:?}", ColorChoice::global());
    ColorChoice::Auto.write_global();
    println!("{:?}", ColorChoice::global());
    let all = [ColorChoice::Auto, ColorChoice::Always, ColorChoice::Never];
    for c in all {
        println!("{:?} {}", c, all.iter().filter(|o| **o == c).count());
    }
    let c = ColorChoice::Always;
    let d = c;
    println!("{:?} {}", d, c == d);
}
