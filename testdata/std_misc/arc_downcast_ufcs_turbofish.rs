// `Arc::downcast::<T>(a)` in UFCS form: the path's turbofish (also a
// generic parameter) picks the target type, like the method-call form.
use std::any::Any;
use std::sync::Arc;

fn pick<T: Any + Send + Sync>(a: Arc<dyn Any + Send + Sync>) -> bool {
    Arc::downcast::<T>(a).is_ok()
}

fn main() {
    let a: Arc<dyn Any + Send + Sync> = Arc::new(String::from("x"));
    println!("{}", Arc::downcast::<String>(a.clone()).is_ok());
    println!("{}", a.clone().downcast::<String>().is_ok());
    println!("{} {}", pick::<String>(a.clone()), pick::<u8>(a));
}
