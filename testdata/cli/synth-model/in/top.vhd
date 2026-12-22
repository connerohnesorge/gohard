entity top is
  port (
    a : in  bit_vector(7 downto 0);
    b : out bit_vector(7 downto 0)
  );
end entity top;

architecture rtl of top is
begin
  u : entity work.core
    port map (d => a, q => b);
end architecture rtl;
