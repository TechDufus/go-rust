//~ E0308
enum Color {
    Red,
    Green(u8),
}

enum Shape {
    Circle,
}

struct Unit;

fn main() {
    let n: isize = 3;
    match n {
        None => {} // E0308
        _ => {}
    }
    let c = Color::Green(1);
    match c {
        Shape::Circle => {} // E0308
        Color::Green(x) => {
            let _: u8 = x;
        }
        Color::Red => {}
    }
    let s = String::from("a");
    match s {
        "a" => {} // E0308: String is not &str
        _ => {}
    }
    match 'x' {
        1 => {} // E0308
        _ => {}
    }
    match &c {
        Color::Red => {} // fine: match ergonomics
        _ => {}
    }
    let flag = true;
    match flag {
        Unit => {} // E0308
    }
}
