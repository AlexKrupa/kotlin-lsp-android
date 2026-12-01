import java.io.File
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Test

class KotlinCompilerOptionsTest : FixtureBuildTest() {

    /**
     * Reads the options of `compileKotlin` in the same way as `KotlinMetadataModelBuilder` of the
     * kotlin-lsp import: a task lookup by name and Groovy property access.
     */
    private fun writeProbe(output: File): File {
        val probe = File(tempDir, "probe.gradle")
        probe.writeText(
            """
            gradle.projectsEvaluated {
                def task = gradle.rootProject.project(':app').tasks.findByName('compileKotlin')
                def options = task.getProperty('compilerOptions')
                new File('${output.absolutePath}').text = (options.optIn.get() + options.freeCompilerArgs.get()).join('\n')
            }
            """.trimIndent()
        )
        return probe
    }

    @Test
    fun givesAndroidModuleCompileKotlinWithOptionsOfSelectedVariant() {
        val projectDir = copyFixture("android")
        File(projectDir, "app/build.gradle.kts").appendText(
            """

            kotlin {
                compilerOptions {
                    optIn.add("com.example.Module")
                    freeCompilerArgs.add("-opt-in=com.example.Free")
                }
            }
            tasks.named { it == "compileProdReleaseKotlin" }.configureEach {
                (this as org.jetbrains.kotlin.gradle.tasks.KotlinCompilationTask<*>).compilerOptions.optIn.add("com.example.Variant")
            }
            """.trimIndent()
        )
        val output = File(tempDir, "options.txt")

        runInitScript(
            projectDir,
            File(tempDir, "output"),
            arguments = listOf("-I", writeProbe(output).absolutePath),
            environment = mapOf("LSP_ANDROID_VARIANT" to "prodRelease"),
        )

        assertEquals(
            listOf("com.example.Module", "com.example.Variant", "-opt-in=com.example.Free"),
            output.readLines(),
        )
    }
}
