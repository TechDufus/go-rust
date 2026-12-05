//~ E0282 E0283
fn make<T: Default>() -> T {
    T::default()
}
fn plain<T>() -> Option<T> {
    None
}
fn where_bound<T>() -> T
where
    T: Default,
{
    T::default()
}
fn a() {
    make();
}
fn b() {
    plain();
}
fn c() {
    let _x = make();
}
fn d() {
    let _ = Vec::new();
}
fn e() {
    // only the tail takes the block's expected type
    let _s: String = { where_bound(); where_bound() };
}
fn main() {}
