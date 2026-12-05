fn apply<F: Fn(i32) -> i32>(f: F, x: i32) -> i32 {
    f(x)
}

fn make_adder(n: i32) -> impl Fn(i32) -> i32 {
    move |x| x + n
}

fn make_counter() -> impl FnMut() -> u32 {
    let mut count = 0;
    move || {
        count += 1;
        count
    }
}

fn compose<A, B, C>(f: impl Fn(A) -> B, g: impl Fn(B) -> C) -> impl Fn(A) -> C {
    move |x| g(f(x))
}

fn main() {
    let double = |x| x * 2;
    println!("{}", apply(double, 21));
    let add5 = make_adder(5);
    println!("{}", add5(10));
    let mut c = make_counter();
    c();
    c();
    println!("counter {}", c());

    let mut total = 0;
    let mut add = |x: i32| total += x;
    add(3);
    add(4);
    println!("total {}", total);

    let v = vec![1, 2, 3, 4, 5, 6];
    let evens: Vec<_> = v.iter().filter(|&&x| x % 2 == 0).cloned().collect();
    println!("{:?}", evens);
    let f = compose(|x: i32| x + 1, |y: i32| y * 10);
    println!("{}", f(4));

    let mut fns: Vec<Box<dyn Fn(i32) -> i32>> = Vec::new();
    for k in 1..=3 {
        fns.push(Box::new(move |x| x * k));
    }
    let results: Vec<i32> = fns.iter().map(|f| f(10)).collect();
    println!("{:?}", results);

    let s = String::from("hello");
    let len = move || s.len();
    println!("len {}", len());

    let mut counter = 0;
    let mut inc = || {
        counter += 1;
    };
    inc();
    inc();
    println!("counter = {}", counter);
    let x = 5;
    let mut y = move || x + 1;
    println!("{} {}", y(), x);
}
