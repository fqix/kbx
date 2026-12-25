package tunctl

// systemVersion counts the changes to theseus-tun that only Windows has:
//
//  1. the domain that completes bare names is in the computer's DNS suffix
//     search list, so that they are found at once
//
// It only ever goes up, also when Version's own number does: the sum has to be
// one that no installed service has.
const systemVersion = 1
