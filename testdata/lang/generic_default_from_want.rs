// `Elem::default()` on a generic struct without turbofish takes its
// arguments from the wanted type: a field, a vec! element, a return value
// (strsim GrowingHashmapChar::allocate).
#[derive(Default, Clone, Debug)]
struct Elem<V> {
    key: u32,
    value: V,
}

#[derive(Default, Clone, Copy, Debug, PartialEq, Eq)]
struct RowId {
    val: isize,
}

struct Map<V> {
    map: Option<Vec<Elem<V>>>,
}

impl<V: Default + Clone> Map<V> {
    fn allocate(&mut self) {
        self.map = Some(vec![Elem::default(); 3]);
    }
}

fn main() {
    let mut m: Map<RowId> = Map { map: None };
    m.allocate();
    println!("{:?}", m.map);
    let e: Elem<u8> = Elem::default();
    let v: Vec<Elem<i64>> = vec![Elem::default(); 2];
    println!("{:?} {:?}", e, v);
}
