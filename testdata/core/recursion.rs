fn fib(n: u32) -> u64 {
    if n < 2 { n as u64 } else { fib(n - 1) + fib(n - 2) }
}

fn ackermann(m: u64, n: u64) -> u64 {
    match (m, n) {
        (0, n) => n + 1,
        (m, 0) => ackermann(m - 1, 1),
        (m, n) => ackermann(m - 1, ackermann(m, n - 1)),
    }
}

fn gcd(a: u64, b: u64) -> u64 {
    if b == 0 { a } else { gcd(b, a % b) }
}

fn hanoi(n: u32, from: char, to: char, via: char, moves: &mut Vec<(char, char)>) {
    if n == 0 { return; }
    hanoi(n - 1, from, via, to, moves);
    moves.push((from, to));
    hanoi(n - 1, via, to, from, moves);
}

fn permutations(items: &[i32]) -> Vec<Vec<i32>> {
    if items.len() <= 1 {
        return vec![items.to_vec()];
    }
    let mut out = Vec::new();
    for i in 0..items.len() {
        let mut rest = items.to_vec();
        let x = rest.remove(i);
        for mut p in permutations(&rest) {
            p.insert(0, x);
            out.push(p);
        }
    }
    out
}

fn solve_queens(n: usize, row: usize, cols: &mut Vec<usize>, count: &mut u32) {
    if row == n {
        *count += 1;
        return;
    }
    for c in 0..n {
        let ok = cols.iter().enumerate().all(|(r, &cc)| cc != c && (row - r) as i64 != (c as i64 - cc as i64).abs());
        if ok {
            cols.push(c);
            solve_queens(n, row + 1, cols, count);
            cols.pop();
        }
    }
}

fn main() {
    println!("{}", fib(20));
    println!("{}", ackermann(2, 3));
    println!("{}", gcd(1071, 462));
    let mut moves = Vec::new();
    hanoi(4, 'A', 'C', 'B', &mut moves);
    println!("{} {:?}", moves.len(), &moves[..3]);
    let p = permutations(&[1, 2, 3]);
    println!("{} {:?}", p.len(), p);
    let mut count = 0;
    solve_queens(6, 0, &mut Vec::new(), &mut count);
    println!("queens(6) = {}", count);
}
