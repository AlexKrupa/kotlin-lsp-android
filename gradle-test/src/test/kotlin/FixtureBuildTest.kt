import java.io.File
import org.gradle.testkit.runner.BuildResult
import org.gradle.testkit.runner.GradleRunner
import org.junit.jupiter.api.io.TempDir

/** Base of the tests that run the init script on a copy of a fixture build. */
abstract class FixtureBuildTest {

    @TempDir
    lateinit var tempDir: File

    protected val initScript = File(System.getProperty("initScript"))
    private val fixtures = File(System.getProperty("fixtures"))
    protected val testKitDir = File(System.getProperty("testKitDir"))
    /** The version of the wrapper, which TestKit runs. It is a `-bin` distribution with no sources. */
    protected val gradleVersion = "9.7.0"
    protected val androidHome = requireNotNull(System.getenv("ANDROID_HOME")) {
        "Set ANDROID_HOME to the Android SDK folder"
    }

    protected fun copyFixture(name: String, target: File = File(tempDir, name)): File {
        File(fixtures, name).copyRecursively(target)
        return target
    }

    protected fun addPlugins(module: File, vararg plugins: String) {
        val buildFile = File(module, "build.gradle.kts")
        buildFile.writeText(buildFile.readText().replaceFirst("\n}", plugins.joinToString("\n    ", "\n    ") + "\n}"))
    }

    /** With KSP or kapt, the import compiles the modules. */
    protected fun addAnnotationProcessorsToSkippedModules(projectDir: File, kspModule: String, kaptModule: String) {
        addPlugins(File(projectDir, kspModule), "id(\"com.google.devtools.ksp\") version \"2.3.4\"")
        addPlugins(File(projectDir, kaptModule), "id(\"com.android.legacy-kapt\") version \"9.3.2\"")
        val processors = mapOf(
            kspModule to "\"ksp\"(\"com.squareup.moshi:moshi-kotlin-codegen:1.15.2\")",
            kaptModule to "\"kapt\"(\"com.google.auto.service:auto-service:1.1.1\")",
        )
        for ((module, processor) in processors) {
            File(projectDir, "$module/build.gradle.kts").appendText("\ndependencies {\n    $processor\n}\n")
        }
    }

    protected fun runInitScript(
        projectDir: File,
        outputDir: File,
        arguments: List<String> = emptyList(),
        environment: Map<String, String> = emptyMap(),
        gradleVersion: String = this.gradleVersion,
        script: File = initScript,
        tasks: List<String> = listOf("lspLibrarySources"),
    ): BuildResult {
        // AGP fails when ANDROID_SDK_ROOT and ANDROID_HOME name different SDKs.
        val baseEnvironment = System.getenv() - setOf("LSP_ANDROID_VARIANT", "KOTLIN_LSP_ANDROID_ALL_VARIANTS", "KOTLIN_LSP_GRADLE_SOURCES", "ANDROID_SDK_ROOT")
        return GradleRunner.create()
            .withProjectDir(projectDir)
            .withTestKitDir(testKitDir)
            .withGradleVersion(gradleVersion)
            .withEnvironment(
                baseEnvironment + mapOf(
                    "ANDROID_HOME" to androidHome,
                    "KOTLIN_LSP_ANDROID_OUTPUT" to outputDir.absolutePath,
                ) + environment
            )
            .withArguments(listOf("-I", script.absolutePath) + tasks + arguments)
            .build()
    }

    /** Runs the init script next to a fake of the import plugin. Prints what the import of kotlin-lsp reads. */
    protected fun runImport(
        projectDir: File,
        outputDir: File,
        tasks: List<String> = emptyList(),
        script: File = initScript,
        gradleVersion: String = this.gradleVersion,
        environment: Map<String, String> = emptyMap(),
    ): BuildResult {
        val pluginScript = File(tempDir, "import-plugin.gradle")
        pluginScript.writeText(
            """
            import com.jetbrains.ls.imports.gradle.IdeaGradleLspPlugin
            import com.jetbrains.ls.imports.gradle.model.builder.android.AndroidVariants

            initscript {
                dependencies {
                    classpath(files('${System.getProperty("fakeImportPlugin")}'))
                }
            }
            apply plugin: IdeaGradleLspPlugin
            // The import reads the projects after the tasks.
            gradle.buildFinished {
                gradle.rootProject.allprojects.findAll { it.plugins.hasPlugin('com.android.library') && it.pluginManager.hasPlugin('com.android.library') }.each {
                    println "library ${'$'}{it.path} ${'$'}{AndroidVariants.getAndroidVariants(it)*.name}"
                }
            }
            """.trimIndent()
        )
        return runInitScript(
            projectDir,
            outputDir,
            // An import has no configuration cache.
            arguments = tasks + "--no-configuration-cache",
            gradleVersion = gradleVersion,
            environment = environment,
            script = pluginScript,
            tasks = listOf("-I", script.absolutePath, "prepareKotlinIdeaImport"),
        )
    }
}
