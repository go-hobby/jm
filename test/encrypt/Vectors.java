import java.util.*;
import java.nio.charset.StandardCharsets;
import org.apache.shardingsphere.encrypt.algorithm.standard.*;
import org.apache.shardingsphere.encrypt.spi.EncryptAlgorithm;

// Run against the customized 5.5.3 classes. No database or live key is needed.
class Vectors {
    public static void main(String[] args) {
        String key = "0123456789abcdef";
        for (EncryptAlgorithm a : new EncryptAlgorithm[]{new AESEncryptAlgorithm(), new AESLIKEEncryptAlgorithm(),
                new SM4EncryptAlgorithm(), new SM4LIKEEncryptAlgorithm(), new SM4AEncryptAlgorithm(),
                new RC4EncryptAlgorithm(), new RC4LIKEEncryptAlgorithm()}) {
            Properties p = new Properties();
            for (String k : List.of("aes-key-value", "rc4-key-value", "sm4-key", "sm4-iv")) p.setProperty(k,key);
            boolean ecb = a.getType().equals("SM4-A");
            p.setProperty("sm4-mode", ecb ? "ECB" : "CBC");
            p.setProperty("sm4-padding", ecb ? "PKCS7Padding" : "PKCS5Padding");
            p.setProperty("digest-algorithm-name","SHA-1");
            a.init(p);
            if (a.encrypt(null,null) != null) throw new AssertionError("NULL");
            for (String s : List.of("", "张三", "13800138000", "Aé陈Бعあ😀", "a".repeat(15),
                    "b".repeat(16), "c".repeat(17), "长文本".repeat(64))) {
                String b64 = Base64.getEncoder().encodeToString(s.getBytes(StandardCharsets.UTF_8));
                System.out.println(a.getType()+"\t"+b64+"\t"+a.encrypt(s,null)+"\t"+s.getBytes(StandardCharsets.UTF_8).length);
            }
        }
    }
}
