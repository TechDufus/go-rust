fn main() {
    let mut count = 0;
    'outer: for i in 0..10 {
        for j in 0..10 {
            if i * j > 20 {
                break 'outer;
            }
            if j > i {
                continue 'outer;
            }
            count += 1;
        }
    }
    println!("{}", count);
    let mut n = 27u64;
    let mut steps = 0;
    while n != 1 {
        n = if n % 2 == 0 { n / 2 } else { 3 * n + 1 };
        steps += 1;
    }
    println!("{}", steps);
    let mut i = 0;
    let v = loop {
        i += 1;
        if i == 7 {
            break i * i;
        }
    };
    println!("{}", v);
    let mut stack = vec![1, 2, 3];
    while let Some(top) = stack.pop() {
        print!("{} ", top);
    }
    println!();
    for i in (0..10).rev().step_by(3) {
        print!("{} ", i);
    }
    println!();
    let x = 'a: {
        if count > 5 {
            break 'a "big";
        }
        "small"
    };
    println!("{}", x);
    let mut fib = vec![0u64, 1];
    for i in 2..50 {
        let next = fib[i - 1] + fib[i - 2];
        fib.push(next);
    }
    println!("{}", fib[49]);
    let total: i32 = (1..=100).filter(|n| n % 3 == 0 || n % 5 == 0).sum();
    println!("{}", total);
}
