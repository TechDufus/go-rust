//~ E0277
trait Speak {
    fn speak(&self) -> String;
}

struct Dog;
struct Rock;

impl Speak for Dog {
    fn speak(&self) -> String {
        "woof".to_string()
    }
}

fn talk<T: Speak>(t: &T) -> String {
    t.speak()
}

fn twice<T>(t: T) -> (T, T)
where
    T: Speak + Clone,
{
    (t.clone(), t)
}

fn main() {
    talk(&Dog);
    talk(&Rock); // E0277: Rock does not implement Speak
    talk(&5u8); // E0277
    let _ = twice(Rock); // E0277
}
