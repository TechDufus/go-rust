// `for` over or-patterns (`for Ok(i) | Err(i) in v`, through `&`, with a
// label), and Vec / array literals of Ok and Err that type each other.
fn main_for() {
    let v: Vec<Result<i32, i32>> = vec![Ok(2), Err(3), Ok(5)];
    let mut w = Vec::new();
    for &(Ok(i) | Err(i)) in &v {
        w.push(i);
    }
    let pairs: Vec<(i32, Result<i32, i32>)> = vec![(1, Ok(4)), (2, Err(7)), (3, Err(9))];
    'outer: for (k, Ok(x) | Err(x)) in pairs.iter().copied() {
        if k == 2 {
            continue 'outer;
        }
        print!("{}:{} ", k, x);
    }
    println!();
    let mut u = Vec::new();
    for Ok(i) | Err(i) in v {
        if i == 3 {
            continue;
        }
        u.push(i * 10);
    }
    println!("{:?} {:?}", w, u);
}
fn main_lit() {
    let v = vec![Ok(2), Err(3), Ok(5)];
    for x in &v {
        match x {
            Ok(i) => print!("ok{} ", i),
            Err(e) => print!("err{} ", e),
        }
    }
    println!();
    let a = [Err('x'), Ok(1u8)];
    println!("{:?}", a);
    let t = (Ok::<i32, &str>(1), Err::<i32, &str>("e"));
    let s: Result<i32, &str> = t.1;
    println!("{:?} {:?}", t.0.map(|n: i32| n + 1).unwrap_or(0), s);
}
fn main() {
    main_for();
    main_lit();
}
