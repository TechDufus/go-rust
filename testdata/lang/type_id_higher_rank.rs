use std::any::{Any, TypeId};

struct RefWrap<'a>(&'a str);
trait AsStr<'a, 'b> {
    fn get(&'a self) -> &'b str;
}
impl<'a> AsStr<'a, 'a> for String {
    fn get(&'a self) -> &'a str {
        self
    }
}

fn wrap(s: &String) -> RefWrap<'_> {
    RefWrap(s)
}

fn id_of<T: Any>(_: T) -> TypeId {
    TypeId::of::<T>()
}

fn main() {
    let a = TypeId::of::<fn(&'static i32, &'static i32)>();
    let b = TypeId::of::<for<'a> fn(&'static i32, &'a i32)>();
    let c = TypeId::of::<for<'a, 'b> fn(&'a i32, &'b i32)>();
    let d = TypeId::of::<for<'a, 'b> fn(&'b i32, &'a i32)>();
    let e = TypeId::of::<for<'a> fn(fn(&'a i32) -> &'a i32)>();
    let f = TypeId::of::<fn(for<'a> fn(&'a i32) -> &'a i32)>();
    let g = TypeId::of::<Box<dyn for<'a> Fn(&'a i32) -> &'a i32>>();
    let h = TypeId::of::<Box<dyn for<'b> Fn(&'b i32) -> &'b i32>>();
    let c1 = id_of(|_: &i32| {});
    let c2 = id_of(|_: &i32| {});
    println!(
        "{} {} {} {} {}",
        a != b && b != c,
        c == d,
        e != f,
        g == h,
        c1 != c2
    );

    let any_fn: Box<dyn Any> = Box::new(wrap as fn(&String) -> RefWrap);
    let bad_fn = any_fn.downcast_ref::<fn(&String) -> RefWrap<'static>>().is_some();

    let s = String::from("hello");
    let any_dyn: Box<dyn Any> = Box::new(Box::new(s) as Box<dyn for<'a> AsStr<'a, 'a>>);
    let bad_dyn = any_dyn.downcast_ref::<Box<dyn for<'a> AsStr<'a, 'static>>>().is_some();
    println!("{} {}", bad_fn, bad_dyn);
}
