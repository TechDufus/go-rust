//~ E0277
use std::fmt::Debug;
use std::hash::Hash;

struct Plain;
#[derive(Clone, Debug, PartialEq)]
struct Derived;
struct Manual;
impl Clone for Manual {
    fn clone(&self) -> Self {
        Manual
    }
}

fn need_clone<T: Clone>(_x: T) {}
fn need_debug<T: Debug>(_x: &T) {}
fn need_eq<T>(_x: T) where T: Eq {}
fn need_hash<T: Hash>(_x: T) {}
fn need_copy<T: Copy>(_x: T) {}
fn need_default<T: Default>(_x: T) {}

fn main() {
    need_clone(Plain); // E0277
    need_clone(Derived);
    need_clone(Manual);
    need_debug(&Plain); // E0277
    need_debug(&Derived);
    need_eq(1.5); // E0277
    need_eq(1);
    need_hash(2.0f32); // E0277
    need_copy(String::new()); // E0277
    need_copy(3u8);
    need_default(Plain); // E0277
}
