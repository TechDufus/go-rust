// `downcast` on owned trait objects: `Arc::downcast::<T>(arc)` through a
// generic T (clap's AnyValue::downcast_into), `Box<dyn Any>::downcast`, and
// `Rc<dyn Any>::downcast()` typed only by the later `unwrap` binding.
use std::any::Any;
use std::rc::Rc;
use std::sync::Arc;

#[derive(Clone, Debug)]
struct Val {
    inner: Arc<dyn Any + Send + Sync>,
    id: u32,
}

impl Val {
    fn new<V: Any + Clone + Send + Sync>(v: V, id: u32) -> Self {
        Val { inner: Arc::new(v), id }
    }
    fn into_t<T: Any + Clone + Send + Sync>(self) -> Result<T, Self> {
        let id = self.id;
        let value = match Arc::downcast::<T>(self.inner) {
            Ok(v) => v,
            Err(inner) => return Err(Self { inner, id }),
        };
        let value = Arc::try_unwrap(value).unwrap_or_else(|arc| (*arc).clone());
        Ok(value)
    }
}

fn main() {
    let v = Val::new(String::from("hello"), 1);
    match v.clone().into_t::<u32>() {
        Ok(n) => println!("u32 {}", n),
        Err(back) => println!("not u32, id {}", back.id),
    }
    let keep = v.clone();
    println!("{:?}", v.into_t::<String>().ok());
    println!("{:?}", keep.into_t::<String>().ok());

    let b: Box<dyn Any> = Box::new(41i64);
    match b.downcast::<String>() {
        Ok(s) => println!("string {}", s),
        Err(b) => match b.downcast::<i64>() {
            Ok(n) => println!("i64 {}", *n + 1),
            Err(_) => println!("neither"),
        },
    }
    let r: Rc<dyn Any> = Rc::new(vec![1u8, 2, 3]);
    let r2 = r.clone();
    let got: Rc<Vec<u8>> = r.downcast().unwrap();
    println!("{:?} {}", got, Rc::strong_count(&got));
    drop(r2);
    println!("{}", Rc::strong_count(&got));
}
