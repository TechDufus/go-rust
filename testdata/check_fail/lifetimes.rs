//~ E0004 E0381 E0515 E0597
enum Dir {
    North,
    South,
    East,
}

fn name(d: Dir) -> &'static str {
    match d {
        Dir::North => "n",
        Dir::South => "s",
    } // E0004: `Dir::East` not covered
}

fn dangling() -> &'static Vec<i32> {
    let v = vec![1];
    &v // E0515
}

fn main() {
    let x: i32;
    println!("{}", x); // E0381

    let r;
    {
        let inner = 5;
        r = &inner; // E0597
    }
    println!("{}", r);

    // Accepted: assigned before use, destructuring assignment, borrow
    // that does not outlive its referent.
    let y: i32;
    y = 1;
    let (a, b);
    (a, b) = (y, 2);
    let s;
    {
        let t = 3;
        s = &t;
        println!("{}", s);
    }
    println!("{} {} {}", a, b, name(Dir::East));
    let _ = dangling();
}
