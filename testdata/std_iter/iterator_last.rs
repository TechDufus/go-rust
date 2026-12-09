// Iterator::last yields the item by value (`s.lines().last().unwrap_or(s)`
// is a &str), consumes the iterator (earlier owned items drop first), and
// leaves the collections behind borrowing iterators intact.
fn last_line(s: &str) -> &str {
    s.lines().last().unwrap_or(s)
}

struct N(u8);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    println!("{:?} {:?}", last_line("a\nb\nc"), last_line(""));
    println!("{:?} {:?}", "x y z".split(' ').last(), "héllo".chars().last());
    let s: Option<String> = ["a", "bb"].iter().map(|x| x.repeat(2)).last();
    println!("{:?}", s);
    let last = vec![N(1), N(2), N(3)].into_iter().last();
    println!("got {}", last.as_ref().map(|n| n.0).unwrap_or(0));
    drop(last);

    let v = vec![String::from("a"), String::from("b")];
    println!("{:?} {:?}", v.iter().last(), v.last());
    let _ = v.iter().last();
    println!("{:?}", v);
    let mut w = vec![String::from("x"), String::from("y")];
    println!("{:?}", w.iter_mut().last());
    println!("{:?} {:?}", w, w.iter().map(|s| s.len()).last());
    println!("{:?} {:?}", w.chunks(1).last(), w.windows(2).last());
    println!("end");
}
