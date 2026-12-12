// A derived-Clone struct holding an Arc<dyn Trait> (aho-corasick's Prefilter)
// cloned directly, through a reference, `Option<&T>::cloned()` and
// `map(|x| x.clone())`: every clone bumps the count and drops release it.
use std::sync::Arc;

trait Finder {
    fn get(&self) -> u8;
}
struct Byte(u8);
impl Finder for Byte {
    fn get(&self) -> u8 {
        self.0
    }
}

#[derive(Clone)]
struct P {
    f: Arc<dyn Finder>,
    n: usize,
}

#[derive(Clone)]
struct Q {
    f: Arc<Byte>,
}

fn main() {
    let p = P { f: Arc::new(Byte(7)), n: 1 };
    let a = p.clone();
    println!("a {}", Arc::strong_count(&p.f));
    let r = &p;
    let b = r.clone();
    println!("b {}", Arc::strong_count(&p.f));
    let o: Option<&P> = Some(&p);
    let c = o.cloned();
    println!("c {}", Arc::strong_count(&p.f));
    let d = o.map(|x| x.clone());
    println!("d {}", Arc::strong_count(&p.f));
    let q = Q { f: Arc::new(Byte(1)) };
    let e = Some(&q).cloned();
    println!("e {}", Arc::strong_count(&q.f));
    drop((a, b, c, d, e));
    println!("{} {}", Arc::strong_count(&p.f), p.f.get() + p.n as u8);
}
