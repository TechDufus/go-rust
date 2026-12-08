// str::splitn / rsplitn (char and str patterns, n = 0, 1, many), BufRead
// for &[u8] (fill_buf / consume), slice windows, binary_search and
// binary_search_by_key, eq_ignore_ascii_case on u8/char/str, and the
// split_at_checked / split_at_unchecked variants.
use std::io::BufRead;

fn main() {
    let s = "a=b=c=d";
    println!("{:?}", s.splitn(2, '=').collect::<Vec<_>>());
    println!("{:?}", s.splitn(10, '=').collect::<Vec<_>>());
    println!("{:?}", s.splitn(1, '=').collect::<Vec<_>>());
    println!("{:?}", s.splitn(0, '=').collect::<Vec<_>>());
    println!("{:?}", s.rsplitn(2, '=').collect::<Vec<_>>());
    println!("{:?}", "x::y::z".rsplitn(3, "::").collect::<Vec<_>>());
    println!("{:?}", "k: v: w".splitn(2, ": ").collect::<Vec<_>>());

    let mut r: &[u8] = b"hello world";
    let mut total = 0;
    loop {
        let n = {
            let buf = r.fill_buf().unwrap();
            if buf.is_empty() {
                break;
            }
            let n = buf.len().min(4);
            total += buf[..n].iter().map(|&b| b as u32).sum::<u32>();
            n
        };
        r.consume(n);
    }
    println!("{}", total);

    let v = [1, 3, 5, 7, 9];
    for w in v.windows(3) {
        print!("{:?} ", w);
    }
    println!("{}", v.windows(9).count());
    println!("{:?} {:?} {:?}", v.binary_search(&7), v.binary_search(&4), v.binary_search(&10));
    let pairs = [(1, 'a'), (4, 'b'), (9, 'c')];
    println!("{:?} {:?}", pairs.binary_search_by_key(&4, |&(k, _)| k), pairs.binary_search_by_key(&5, |p| p.0));
    let words = vec!["apple".to_string(), "kiwi".to_string(), "pear".to_string()];
    println!("{:?}", words.binary_search(&"kiwi".to_string()));

    println!("{} {} {}", b'a'.eq_ignore_ascii_case(&b'A'), 'z'.eq_ignore_ascii_case(&'Z'), b'a'.eq_ignore_ascii_case(&b'b'));
    println!("{} {}", "HeLLo".eq_ignore_ascii_case("hello"), "abc".eq_ignore_ascii_case("abd"));

    let t = "héllo";
    println!("{:?} {:?} {:?}", t.split_at_checked(1), t.split_at_checked(2), t.split_at_checked(9));
    let sl = [1u8, 2, 3, 4];
    println!("{:?} {:?}", sl.split_at_checked(2), sl.split_at_checked(5));
    let (a, b) = unsafe { sl.split_at_unchecked(1) };
    println!("{:?} {:?}", a, b);
}
