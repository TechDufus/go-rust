//~ E0119
trait Even {}
trait Odd {}
trait MyTrait {}
trait Other {}

// two blanket impls: some type may implement both bounds
impl<T: Even> MyTrait for T {}
impl<T: Odd> MyTrait for T {}

// a blanket impl and a type that does implement its bound
struct Yes;
impl Odd for Yes {}
impl<T> Other for T where T: Odd {}
impl Other for Yes {}

// fine: a type of this crate that does not implement the bound
trait Third {}
struct No;
impl<T: Even + Clone> Third for T {}
impl Third for No {}

// fine: a derived bound the type lacks
trait Fourth {}
#[derive(Debug)]
struct Plain;
impl<T: Even> Fourth for T {}
impl Fourth for Plain {}

fn main() {}
