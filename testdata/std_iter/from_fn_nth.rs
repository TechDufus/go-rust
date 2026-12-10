// iter::from_fn sources (an impl Iterator capturing state; Item from the fn's
// return type) with count / nth, nth on a boxed dyn Iterator (lazy, reusable).
struct S {
    links: Vec<usize>,
    pids: Vec<u32>,
}

impl S {
    fn iter_matches(&self, start: usize) -> impl Iterator<Item = u32> + '_ {
        let mut link = start;
        core::iter::from_fn(move || {
            if link == 0 {
                return None;
            }
            let pid = self.pids[link];
            link = self.links[link];
            Some(pid)
        })
    }
    fn match_len(&self, s: usize) -> usize {
        self.iter_matches(s).count()
    }
    fn match_pattern(&self, s: usize, i: usize) -> u32 {
        self.iter_matches(s).nth(i).unwrap()
    }
}

fn naturals() -> impl Iterator<Item = u64> {
    let mut n = 0;
    std::iter::from_fn(move || {
        n += 1;
        Some(n)
    })
}

fn main() {
    let s = S { links: vec![0, 0, 1, 2], pids: vec![0, 10, 20, 30] };
    println!("{} {} {} {}", s.match_len(3), s.match_pattern(3, 0), s.match_pattern(3, 2), s.iter_matches(3).nth(5).is_none());
    println!("{:?}", naturals().nth(1000));
    let mut it: Box<dyn Iterator<Item = String>> = Box::new(vec!["a".to_string(), "b".into(), "c".into(), "d".into()].into_iter());
    println!("{:?} {:?} {:?}", it.nth(1), it.next(), it.nth(5));
}
