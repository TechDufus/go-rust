use std::fmt;
use std::collections::BTreeMap;

trait Observer {
    fn notify(&self, ev: &str) -> String;
}

struct Logger { prefix: String }
impl Observer for Logger {
    fn notify(&self, ev: &str) -> String { format!("{}{}", self.prefix, ev) }
}

struct Bus<'a> { observers: Vec<&'a dyn Observer> }
impl<'a> Bus<'a> {
    fn emit(&self, ev: &str) -> Vec<String> { self.observers.iter().map(|o| o.notify(ev)).collect() }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, PartialOrd, Ord)]
enum Suit { Clubs, Diamonds, Hearts, Spades }

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
struct Card { rank: u8, suit: Suit }

impl fmt::Display for Card {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        let r = match self.rank { 11 => "J".to_string(), 12 => "Q".to_string(), 13 => "K".to_string(), 14 => "A".to_string(), n => n.to_string() };
        let s = match self.suit { Suit::Clubs => '♣', Suit::Diamonds => '♦', Suit::Hearts => '♥', Suit::Spades => '♠' };
        write!(f, "{}{}", r, s)
    }
}

trait Double { fn double(&self) -> Self; }
impl Double for i32 { fn double(&self) -> i32 { self * 2 } }
impl Double for String { fn double(&self) -> String { format!("{}{}", self, self) } }

trait Greet { fn hello(&self) -> String { "hello".to_string() } }
impl<T: fmt::Debug> Greet for Vec<T> {}

struct Meters(f64);
struct Feet(f64);
impl From<Feet> for Meters {
    fn from(f: Feet) -> Meters { Meters(f.0 * 0.3048) }
}

fn main() {
    let l1 = Logger { prefix: "[a] ".to_string() };
    let l2 = Logger { prefix: "[b] ".to_string() };
    let bus = Bus { observers: vec![&l1, &l2] };
    println!("{:?}", bus.emit("start"));
    let mut hand = vec![
        Card { rank: 14, suit: Suit::Spades },
        Card { rank: 10, suit: Suit::Hearts },
        Card { rank: 10, suit: Suit::Clubs },
        Card { rank: 2, suit: Suit::Diamonds },
    ];
    hand.sort();
    let shown: Vec<String> = hand.iter().map(|c| c.to_string()).collect();
    println!("{}", shown.join(" "));
    hand.sort_by(|a, b| b.cmp(a));
    println!("{}", hand[0]);
    let mut by_suit: BTreeMap<Suit, u32> = BTreeMap::new();
    for c in &hand { *by_suit.entry(c.suit).or_insert(0) += c.rank as u32; }
    println!("{:?}", by_suit);
    println!("{} {}", 21.double(), "ab".to_string().double());
    println!("{}", vec![1, 2].hello());
    let m: Meters = Feet(10.0).into();
    println!("{:.3}", m.0);
    let m2 = Meters::from(Feet(1.0));
    println!("{:.4}", m2.0);
    println!("{}", Suit::Hearts > Suit::Clubs);
    println!("{:?}", Suit::Diamonds.max(Suit::Clubs));
}
