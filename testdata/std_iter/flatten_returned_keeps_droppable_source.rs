// A Flatten adapter returned from a fn owns its `into_iter()` source: the
// temporary must not be dropped (emptied) at the end of the statement when
// the items hold droppable values (Arc<dyn Any>).
use std::any::Any;
use std::sync::Arc;

#[derive(Clone)]
struct A(Arc<dyn Any + Send + Sync>);

struct M {
    vals: Vec<Vec<A>>,
}

impl M {
    fn flat(self) -> std::iter::Flatten<std::vec::IntoIter<Vec<A>>> {
        self.vals.into_iter().flatten()
    }
}

fn main() {
    let m = M { vals: vec![vec![A(Arc::new(7u8)), A(Arc::new(8u8))], vec![A(Arc::new(9u8))]] };
    println!("{} {}", m.vals.len(), m.vals[0].len());
    println!("{}", m.flat().count());
    let m2 = M { vals: vec![vec![A(Arc::new(7u8)), A(Arc::new(8u8))], vec![A(Arc::new(9u8))]] };
    println!("{}", m2.vals.into_iter().flatten().count());
}
