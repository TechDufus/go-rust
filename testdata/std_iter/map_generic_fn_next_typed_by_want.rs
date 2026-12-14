// `vals.into_iter().flatten().map(unwrap_downcast_into).next()` wanted as
// Option<T> (clap's ArgMatches::try_remove_one): the generic fn item
// mapper's T is the wanted item.
use std::any::Any;
use std::sync::Arc;

#[derive(Clone)]
struct AnyValue {
    inner: Arc<dyn Any + Send + Sync>,
}

fn unwrap_downcast_into<T: Any + Clone + Send + Sync + 'static>(value: AnyValue) -> T {
    match Arc::downcast::<T>(value.inner) {
        Ok(v) => Arc::try_unwrap(v).unwrap_or_else(|a| (*a).clone()),
        Err(_) => panic!("wrong type"),
    }
}

struct Matched {
    vals: Vec<Vec<AnyValue>>,
}

impl Matched {
    fn into_vals_flatten(self) -> std::iter::Flatten<std::vec::IntoIter<Vec<AnyValue>>> {
        self.vals.into_iter().flatten()
    }
}

fn first<T: Any + Clone + Send + Sync + 'static>(m: Option<Matched>) -> Result<Option<T>, String> {
    match m {
        Some(values) => Ok(values.into_vals_flatten().map(unwrap_downcast_into).next()),
        None => Ok(None),
    }
}

fn main() {
    let v = |x: u8| AnyValue { inner: Arc::new(x) };
    let m = Matched { vals: vec![vec![v(7), v(8)], vec![v(9)]] };
    println!("{:?}", first::<u8>(Some(m)));
    println!("{:?}", first::<u8>(None));
    let s = Matched { vals: vec![vec![AnyValue { inner: Arc::new(String::from("hi")) }]] };
    println!("{:?}", first::<String>(Some(s)));
}
