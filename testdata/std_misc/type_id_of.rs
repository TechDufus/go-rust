// TypeId::of::<T>() equality and hashing: equal exactly for equal
// monomorphized types (anyhow downcasts by TypeId).
use std::any::TypeId;
use std::collections::HashSet;

struct W<T>(T);

fn same<A: 'static, B: 'static>() -> bool {
    TypeId::of::<A>() == TypeId::of::<B>()
}

fn main() {
    println!("{} {} {}", same::<u8, u8>(), same::<u8, i8>(), same::<W<u32>, W<u32>>());
    println!("{} {}", same::<String, &'static str>(), same::<Vec<W<u8>>, Vec<W<i8>>>());
    let mut s = HashSet::new();
    s.insert(TypeId::of::<u8>());
    s.insert(TypeId::of::<u8>());
    s.insert(TypeId::of::<u16>());
    println!("{}", s.len());
}
