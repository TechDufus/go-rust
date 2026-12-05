//~ E0716
fn id<T>(x: T) -> T {
    x
}
fn first<'a>(x: &'a String, _y: &String) -> &'a String {
    x
}
fn pick(x: &String) -> &str {
    x
}
fn len(x: &String) -> usize {
    x.len()
}
struct W<'a>(&'a String);
fn main() {
    let a = id(&String::new());
    println!("{}", a);
    let b = pick(&String::from("x"));
    println!("{}", b);
    let s = String::new();
    let c = first(&String::new(), &String::new());
    println!("{}", c);
    let d = first(&s, &String::new());
    println!("{}", d);
    let e = len(&String::new());
    println!("{}", e);
    let f = id(&String::new());
    let _ = f;
    let g = &id(3);
    println!("{}", g);
    let h = W(&String::new());
    println!("{}", h.0);
    let i = id(&5);
    println!("{}", i);
    let j = id(&*Box::new(1));
    println!("{}", j);
    let k = id(&vec![1]);
    println!("{:?}", k);
    let l;
    l = id(&String::new());
    println!("{}", l);
    let m = id(&String::new());
}
