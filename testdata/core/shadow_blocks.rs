fn main() {
    let x = 5;
    let x = x + 1;
    {
        let x = x * 2;
        println!("inner {}", x);
    }
    println!("outer {}", x);
    let spaces = "   ";
    let spaces = spaces.len();
    println!("{}", spaces);
    let y = {
        let a = 3;
        a * a + 1
    };
    println!("{}", y);
    let z = if y > 5 { "big" } else { "small" };
    println!("{}", z);
    let parity = match y % 2 { 0 => "even", _ => "odd" };
    println!("{}", parity);
    let v = (1..=4).map(|i| { let sq = i * i; sq + 1 }).collect::<Vec<i32>>();
    println!("{:?}", v);
    fn helper(n: i32) -> i32 { n * 100 }
    println!("{}", helper(3));
    const K: i32 = 7;
    println!("{}", K + helper(1));
    let unit = ();
    println!("{:?}", unit);
    let tuple = (1, "two", 3.0);
    let (a, b, c) = tuple;
    println!("{} {} {}", a, b, c);
    println!("{}", tuple.1);
    struct Local { v: i32 }
    impl Local { fn get(&self) -> i32 { self.v } }
    println!("{}", Local { v: 9 }.get());
    let label = loop { break "done"; };
    println!("{}", label);
    let nested = Some(Some(3));
    if let Some(Some(n)) = nested { println!("n={}", n); }
    let opt: Option<i32> = None;
    let val = opt.unwrap_or_default();
    println!("{}", val);
    let Some(q) = Some(10) else { panic!() };
    println!("{}", q);
    let r = if let Some(w) = opt { w } else { -1 };
    println!("{}", r);
}
