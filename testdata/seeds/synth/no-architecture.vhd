-- An entity without an architecture was a nil pointer.
-- seed: 0
-- want: synth/unsupported
entity top is
  port (a : in bit; b : out bit);
end entity;
